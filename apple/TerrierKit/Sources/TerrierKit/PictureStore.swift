import CoreGraphics
import CryptoKit
import Foundation
import ImageIO
import UniformTypeIdentifiers

/// X の投稿の画像の、縮めた写し。置き場(iCloud)の外の、この Mac の Caches に持つ。
///
/// 場所は `<dir>/<資料の ID>/<URL の印>-<幅>x<高さ>.jpg`。資料ごとのフォルダなので、投稿の中身を消す CLI
/// (`terrier x rescan`・`purge`)は、フォルダごと消せる。大きさを名前に入れておき、画像を開かずに並べられるようにする。
public actor PictureStore {
    public struct Picture: Equatable, Sendable {
        public let file: URL
        public let width: Int
        public let height: Int
        public var aspect: Double { Double(width) / Double(max(1, height)) }
    }

    public enum Failure: Error, Equatable {
        case notAllowed          // X の画像サーバーでない
        case badResponse(Int)
        case tooLarge
        case notAnImage
        case recentlyFailed      // さっき取れなかった(しばらく聞き直さない)
        case removed             // 取っているあいだに、投稿の中身が消えた

        /// しばらくすれば、取れるかもしれない
        public var mayPass: Bool {
            switch self {
            case .recentlyFailed: return true
            case .badResponse(let c): return c == 429 || c >= 500
            default: return false
            }
        }
    }

    private struct Entry { var picture: Picture; var bytes: Int; var used: Date }

    static let maxPixel = 1200
    static let maxDownload = 30 * 1024 * 1024
    private let dir: URL
    private let session: URLSession
    private let limit: Int
    private let retryAfter: TimeInterval
    private var entries: [String: Entry] = [:]          // "<資料の ID>/<URL の印>"
    private var total = 0
    private var scanned = false
    /// 取っている途中の画像。待っている人がいなくなったら、やめる
    private final class Job {
        var task: Task<Picture, Error>!
        var waiters = 0
    }
    private var running: [String: Job] = [:]
    private var retryAt: [String: Date] = [:]
    /// いまの索引で、写しを持ってよい画像。nil は、まだ索引を読んでいない
    private var allowed: [String: Set<String>]?
    private var slots: Int
    private var waiting: [CheckedContinuation<Void, Never>] = []

    /// - Parameter limit: 写し全体の大きさの上限(バイト)。超えたら、長く見ていないものから消す
    public init(dir: URL, session: URLSession? = nil, limit: Int = 2 << 30, parallel: Int = 6, retryAfter: TimeInterval = 600) {
        self.dir = dir
        self.session = session ?? URLSession(configuration: Self.configuration())
        self.limit = limit
        self.slots = parallel
        self.retryAfter = retryAfter
    }

    /// `~/Library/Caches/dev.shiroinock.terrier/images`(CLI の config.PicturesDir と同じ)
    public static var defaultDirectory: URL {
        FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask)[0].appendingPathComponent("dev.shiroinock.terrier/images")
    }

    /// Cookie・認証・HTTP の控えを持たない通信
    static func configuration() -> URLSessionConfiguration {
        let c = URLSessionConfiguration.ephemeral
        c.httpShouldSetCookies = false
        c.httpCookieAcceptPolicy = .never
        c.httpCookieStorage = nil
        c.urlCredentialStorage = nil
        c.urlCache = nil
        c.timeoutIntervalForRequest = 20
        c.timeoutIntervalForResource = 60
        return c
    }

    /// 取りに行ってよいのは、X の画像サーバー(https)だけ
    public static func isAllowed(_ url: URL) -> Bool {
        guard url.scheme?.lowercased() == "https", let h = url.host?.lowercased(), url.user == nil, url.port == nil else { return false }
        return h == "twimg.com" || h.hasSuffix(".twimg.com")
    }

    /// 手元にある写し。通信はしない。
    public func cached(itemID: String, url: URL) -> Picture? {
        scan()
        guard let key = Self.key(itemID, url), var e = entries[key] else { return nil }
        guard FileManager.default.fileExists(atPath: e.picture.file.path) else { forget(key); return nil }   // CLI が消した
        let now = Date()
        if now.timeIntervalSince(e.used) > 86_400 {   // 見た日を残す(日に 1 回)
            e.used = now
            entries[key] = e
            try? FileManager.default.setAttributes([.modificationDate: now], ofItemAtPath: e.picture.file.path)
        }
        return e.picture
    }

    /// 写しを返す。無ければ X から取って、縮めて持つ。同じ画像を同時に 2 度は取らない。
    public func picture(itemID: String, url: URL) async throws -> Picture {
        if let p = cached(itemID: itemID, url: url) { return p }
        guard let key = Self.key(itemID, url), Self.isAllowed(url) else { throw Failure.notAllowed }
        guard isKept(itemID, url) else { throw Failure.removed }
        try Task.checkCancellation()
        let job: Job
        if let j = running[key] {
            job = j
        } else {
            if let at = retryAt[key], Date() < at { throw Failure.recentlyFailed }
            job = Job()
            running[key] = job
            job.task = Task { [weak job] in
                defer { if let job, running[key] === job { running[key] = nil } }
                do {
                    let p = try await fetch(key: key, itemID: itemID, url: url)
                    retryAt[key] = nil
                    return p
                } catch {
                    if let wait = waitAfter(error) { retryAt[key] = Date().addingTimeInterval(wait) }
                    throw error
                }
            }
        }
        job.waiters += 1
        return try await withTaskCancellationHandler {
            try await job.task.value
        } onCancel: {
            Task { await self.leave(key, job) }
        }
    }

    /// カードが画面の外へ出た。ほかに待っている人がいなければ、取るのをやめる
    private func leave(_ key: String, _ job: Job) {
        job.waiters -= 1
        guard job.waiters == 0, running[key] === job else { return }
        running[key] = nil   // このあとに見えた人は、新しく取る
        job.task.cancel()
    }

    /// 取れなかったあと、聞き直すまでの秒数。nil はすぐ聞き直してよい
    private func waitAfter(_ error: Error) -> TimeInterval? {
        switch error {
        case is CancellationError, Failure.removed: return nil
        case let e as URLError where e.code == .cancelled: return nil
        case is URLError: return min(5, retryAfter)              // つながっていない・時間切れ。すぐ戻ることが多い
        case Failure.badResponse(let c) where c == 429 || c >= 500: return min(60, retryAfter)
        default: return retryAfter                                // 無い・画像でない
        }
    }

    /// 索引を読み直したときに呼ぶ。索引に無い画像(投稿が消えた・資料が消えた)の写しを消す。
    /// - Parameter images: 資料の ID ごとの、画像の URL
    public func keep(only images: [String: [URL]]) {
        scan()
        let ok = images.mapValues { Set($0.map(Self.mark)) }
        allowed = ok
        for key in Array(entries.keys) {
            let parts = key.split(separator: "/")
            if ok[String(parts[0])]?.contains(String(parts[1])) != true { remove(key) }
        }
        let fm = FileManager.default
        for name in (try? fm.contentsOfDirectory(atPath: dir.path)) ?? [] where ok[name]?.isEmpty != false {
            try? fm.removeItem(at: dir.appendingPathComponent(name))
        }
    }

    public var bytes: Int { scan(); return total }

    // MARK: 中

    private func isKept(_ itemID: String, _ url: URL) -> Bool {
        guard let allowed else { return true }
        return allowed[itemID]?.contains(Self.mark(url)) == true
    }

    static func mark(_ url: URL) -> String {
        SHA256.hash(data: Data(url.absoluteString.utf8)).prefix(10).map { String(format: "%02x", $0) }.joined()
    }

    /// 資料の ID はファイルから来る値なので、ULID の形でなければ使わない(フォルダの外へ出ないように)
    private static func key(_ itemID: String, _ url: URL) -> String? {
        guard itemID.utf8.count == 26, itemID.utf8.allSatisfy({ (48...57).contains($0) || (97...122).contains($0) }) else { return nil }
        return itemID + "/" + mark(url)
    }

    private func scan() {
        guard !scanned else { return }
        scanned = true
        let fm = FileManager.default
        for item in (try? fm.contentsOfDirectory(atPath: dir.path)) ?? [] {
            let folder = dir.appendingPathComponent(item)
            let files = (try? fm.contentsOfDirectory(at: folder, includingPropertiesForKeys: [.fileSizeKey, .contentModificationDateKey])) ?? []
            for f in files {
                let parts = f.deletingPathExtension().lastPathComponent.split(separator: "-")
                let size = parts.last?.split(separator: "x").compactMap { Int($0) } ?? []
                guard parts.count == 2, size.count == 2, f.pathExtension == "jpg" else { try? fm.removeItem(at: f); continue }
                let v = try? f.resourceValues(forKeys: [.fileSizeKey, .contentModificationDateKey])
                add(item + "/" + parts[0], Entry(picture: Picture(file: f, width: size[0], height: size[1]),
                                                 bytes: v?.fileSize ?? 0, used: v?.contentModificationDate ?? .distantPast))
            }
        }
        trim()
    }

    private func add(_ key: String, _ e: Entry) {
        forget(key)
        entries[key] = e
        total += e.bytes
    }

    private func forget(_ key: String) {
        if let old = entries.removeValue(forKey: key) { total -= old.bytes }
    }

    private func remove(_ key: String) {
        if let e = entries[key] { try? FileManager.default.removeItem(at: e.picture.file) }
        forget(key)
    }

    private func acquire() async {
        if slots > 0 { slots -= 1; return }
        await withCheckedContinuation { waiting.append($0) }
    }

    private func release() {
        // あとから見えたものを先に取る(速く流したとき、通り過ぎたものを待たない)
        if let next = waiting.popLast() { next.resume() } else { slots += 1 }
    }

    private func fetch(key: String, itemID: String, url: URL) async throws -> Picture {
        await acquire()
        defer { release() }
        try Task.checkCancellation()   // 待っているあいだに、要らなくなった
        var req = URLRequest(url: url)
        req.httpShouldHandleCookies = false
        let (tmp, resp) = try await session.download(for: req, delegate: RedirectGuard())
        defer { try? FileManager.default.removeItem(at: tmp) }
        guard let http = resp as? HTTPURLResponse, http.statusCode == 200 else {
            throw Failure.badResponse((resp as? HTTPURLResponse)?.statusCode ?? 0)
        }
        let size = (try? FileManager.default.attributesOfItem(atPath: tmp.path)[.size] as? Int) ?? 0
        guard size <= Self.maxDownload else { throw Failure.tooLarge }
        let (data, w, h) = try await Task.detached(priority: .utility) { try Self.shrink(tmp) }.value
        // 取っているあいだに索引が変わって、投稿の中身が消えたかもしれない
        guard isKept(itemID, url) else { throw Failure.removed }
        try Task.checkCancellation()
        let folder = dir.appendingPathComponent(itemID)
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        let file = folder.appendingPathComponent("\(Self.mark(url))-\(w)x\(h).jpg")
        try data.write(to: file, options: .atomic)
        let p = Picture(file: file, width: w, height: h)
        add(key, Entry(picture: p, bytes: data.count, used: Date()))
        trim(except: key)
        return p
    }

    private func trim(except: String? = nil) {
        guard total > limit else { return }
        // 毎回は並べ替えないように、上限の 9 割まで一度に減らす
        for (key, _) in entries.sorted(by: { $0.value.used < $1.value.used }) where key != except {
            remove(key)
            if total <= limit / 10 * 9 { break }
        }
    }

    /// 長い辺を `maxPixel` までに縮めた JPEG にする(向きを直し、位置などの付いた情報は写さない)
    static func shrink(_ file: URL) throws -> (Data, Int, Int) {
        guard let src = CGImageSourceCreateWithURL(file as CFURL, [kCGImageSourceShouldCache: false] as CFDictionary) else { throw Failure.notAnImage }
        let opt: [CFString: Any] = [kCGImageSourceCreateThumbnailFromImageAlways: true, kCGImageSourceCreateThumbnailWithTransform: true,
                                    kCGImageSourceThumbnailMaxPixelSize: maxPixel]
        guard let img = CGImageSourceCreateThumbnailAtIndex(src, 0, opt as CFDictionary) else { throw Failure.notAnImage }
        // 透けた所は JPEG で黒くなるので、白の上に描く
        guard let ctx = CGContext(data: nil, width: img.width, height: img.height, bitsPerComponent: 8, bytesPerRow: 0,
                                  space: CGColorSpace(name: CGColorSpace.sRGB)!, bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue) else { throw Failure.notAnImage }
        let r = CGRect(x: 0, y: 0, width: img.width, height: img.height)
        ctx.setFillColor(CGColor(red: 1, green: 1, blue: 1, alpha: 1))
        ctx.fill(r)
        ctx.draw(img, in: r)
        let out = NSMutableData()
        guard let flat = ctx.makeImage(),
              let dst = CGImageDestinationCreateWithData(out, UTType.jpeg.identifier as CFString, 1, nil) else { throw Failure.notAnImage }
        CGImageDestinationAddImage(dst, flat, [kCGImageDestinationLossyCompressionQuality: 0.8] as CFDictionary)
        guard CGImageDestinationFinalize(dst) else { throw Failure.notAnImage }
        return (out as Data, img.width, img.height)
    }
}

/// X の画像サーバーの外へは、付いて行かない
private final class RedirectGuard: NSObject, URLSessionTaskDelegate, Sendable {
    func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                    newRequest request: URLRequest) async -> URLRequest? {
        guard let u = request.url, PictureStore.isAllowed(u) else { return nil }
        return request
    }
}
