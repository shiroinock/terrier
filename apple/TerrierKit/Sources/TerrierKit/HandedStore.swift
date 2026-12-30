import Foundation

/// ほかのアプリ(garenne)に渡した資料の写し。
///
/// 置き場は iCloud Drive の中なので、macOS は、許されていないアプリの下で動く CLI には読ませない。人が「garenne に渡す」を
/// 押した資料だけを、置き場の外の `$XDG_STATE_HOME/terrier/handed/<資料の ID>/` に写し、`terrier show` がそれを読む。
///
/// - `item.md`: 資料のファイルのまま。更新日時が、渡した時刻
/// - `root`: 写した元の置き場のパス
/// - `<URL の印>-<幅>x<高さ>.jpg`: 縮めた画像(`PictureStore` と同じ名前)
///
/// 本人だけが読める。7 日たったとき、資料が消えたとき、投稿の中身が消えたときに消す。消すのは CLI(`internal/handed`)も行う。
public struct HandedStore: Sendable {
    public static let life: TimeInterval = 7 * 86_400

    public struct Source: Sendable {
        public let id: String
        /// 置き場からの相対パス
        public let path: String
        public let pictures: [URL]
        public init(id: String, path: String, pictures: [URL]) { self.id = id; self.path = path; self.pictures = pictures }
    }

    public enum Failure: Error, Equatable, CustomStringConvertible {
        case notAnItem      // items/ の資料でない(保管庫など)
        case otherID
        case changed        // 写しているあいだに、元が変わった

        public var description: String {
            switch self {
            case .notAnItem: return "置き場の資料でない"
            case .otherID: return "ファイルの中の ID が違う"
            case .changed: return "写しているあいだに資料が変わった。もう一度押す"
            }
        }
    }

    public let dir: URL

    /// - Parameter stateDir: `$XDG_STATE_HOME/terrier`(CLI の config.StateDir と同じ)
    public init(stateDir: URL) { dir = stateDir.appendingPathComponent("handed") }

    /// 資料を写す。1 件でも写せなければ、何も残さずに投げる。
    /// - Returns: これまで写しが無かった資料の ID(渡せなかったときに `drop` するため)
    @discardableResult
    public func put(root: URL, _ items: [Source]) throws -> [String] {
        let fm = FileManager.default
        try fm.createDirectory(at: dir.deletingLastPathComponent(), withIntermediateDirectories: true)
        try fm.createDirectory(at: dir, withIntermediateDirectories: true, attributes: Self.onlyMe)
        try fm.setAttributes(Self.onlyMe, ofItemAtPath: dir.path)
        var made: [(id: String, tmp: URL, from: URL, data: Data)] = []
        defer { for m in made { try? fm.removeItem(at: m.tmp) } }
        for it in items {
            let from = try Self.file(root: root, it)
            let data = try Self.read(from)
            guard let text = String(data: data, encoding: .utf8), MarkdownFile(parsing: text)?.scalar("id") == it.id else { throw Failure.otherID }
            let tmp = scratch()
            made.append((it.id, tmp, from, data))
            try fm.createDirectory(at: tmp, withIntermediateDirectories: false, attributes: Self.onlyMe)
            for p in it.pictures { try Self.write(Data(contentsOf: p), to: tmp.appendingPathComponent(p.lastPathComponent)) }
            try Self.write(Data(root.path.utf8), to: tmp.appendingPathComponent("root"))
            try Self.write(data, to: tmp.appendingPathComponent("item.md"))
        }
        let had = Set(ids())
        let new = made.map(\.id).filter { !had.contains($0) }
        do {
            for m in made {
                let to = dir.appendingPathComponent(m.id)
                if had.contains(m.id) {
                    let old = scratch()
                    try fm.moveItem(at: to, to: old)
                    defer { try? fm.removeItem(at: old) }
                    try fm.moveItem(at: m.tmp, to: to)
                } else {
                    try fm.moveItem(at: m.tmp, to: to)
                }
            }
            // 写しているあいだに CLI が投稿の中身を消したら、消したはずの中身を残さない
            for m in made where try Self.read(m.from) != m.data { throw Failure.changed }
        } catch {
            drop(made.map(\.id))
            throw error
        }
        return new
    }

    public func drop(_ ids: [String]) {
        for id in ids where Self.isID(id) { try? FileManager.default.removeItem(at: dir.appendingPathComponent(id)) }
    }

    /// いまある写しの、資料の ID
    public func ids() -> [String] {
        ((try? FileManager.default.contentsOfDirectory(atPath: dir.path)) ?? []).filter(Self.isID).sorted()
    }

    /// 7 日たった写しと、途中で終わった書きかけを消す
    public func expire(now: Date = Date()) {
        let fm = FileManager.default
        func age(_ u: URL) -> TimeInterval? {
            (try? fm.attributesOfItem(atPath: u.path)[.modificationDate] as? Date).map { now.timeIntervalSince($0) }
        }
        for name in (try? fm.contentsOfDirectory(atPath: dir.path)) ?? [] {
            let u = dir.appendingPathComponent(name)
            if Self.isID(name) {
                if age(u.appendingPathComponent("item.md")).map({ $0 >= Self.life }) ?? true { try? fm.removeItem(at: u) }
            } else if name.hasPrefix("."), name.hasSuffix(".tmp"), let a = age(u), a >= 3600 {
                try? fm.removeItem(at: u)
            }
        }
    }

    /// `expire` に加えて、置き場から消えた資料と、投稿の中身が消えた資料の写しを消す。別の置き場から写したものは、7 日まで残す。
    /// - Parameter paths: 索引にある資料の、ID ごとの相対パス。索引を読めなかったときは呼ばない
    public func sweep(root: URL, paths: [String: String], now: Date = Date()) {
        expire(now: now)
        for id in ids() {
            let folder = dir.appendingPathComponent(id)
            guard (try? String(contentsOf: folder.appendingPathComponent("root"), encoding: .utf8)) == root.path else { continue }
            guard let path = paths[id] else { drop([id]); continue }
            guard let from = try? Self.file(root: root, Source(id: id, path: path, pictures: [])),
                  let now = try? Self.read(from), let was = try? Data(contentsOf: folder.appendingPathComponent("item.md")), now != was,
                  let text = String(data: now, encoding: .utf8), let f = MarkdownFile(parsing: text) else { continue }
            if Self.isTakenOut(f) { drop([id]) }
        }
    }

    // MARK: 中

    private static let onlyMe: [FileAttributeKey: Any] = [.posixPermissions: 0o700]

    /// X の投稿で、中身を消してあるか(`purge --all` は x の欄ごと消す)
    private static func isTakenOut(_ f: MarkdownFile) -> Bool {
        if f.nested("x", "state") == "unavailable" { return true }
        guard let host = f.scalar("url").flatMap(URL.init(string:))?.host?.lowercased() else { return false }
        let isX = ["x.com", "twitter.com"].contains { host == $0 || host.hasSuffix("." + $0) }
        return isX && !f.front.contains { $0.hasPrefix("x:") }
    }

    /// 資料の ID は索引やフォルダの名前から来る値なので、ULID の形でなければ使わない
    public static func isID(_ s: String) -> Bool {
        s.utf8.count == 26 && s.allSatisfy { "0123456789abcdefghjkmnpqrstvwxyz".contains($0) }
    }

    /// 写してよいのは items/ の中の資料だけ
    private static func file(root: URL, _ it: Source) throws -> URL {
        let url = try ItemStore.resolve(root: root, path: it.path)
        guard isID(it.id), url.pathExtension == "md", url.path.hasPrefix(root.standardizedFileURL.path + "/items/"),
              (try? FileManager.default.attributesOfItem(atPath: url.path)[.type] as? FileAttributeType) != .typeSymbolicLink else { throw Failure.notAnItem }
        return url
    }

    private static func read(_ url: URL) throws -> Data {
        var result: Result<Data, Error> = .failure(CocoaError(.fileReadUnknown))
        var problem: NSError?
        NSFileCoordinator(filePresenter: nil).coordinate(readingItemAt: url, options: [], error: &problem) { u in
            result = Result { try Data(contentsOf: u) }
        }
        if let problem { throw problem }
        return try result.get()
    }

    private func scratch() -> URL { dir.appendingPathComponent(".\(UUID().uuidString).tmp") }

    private static func write(_ data: Data, to url: URL) throws {
        guard FileManager.default.createFile(atPath: url.path, contents: data, attributes: [.posixPermissions: 0o600]) else {
            throw CocoaError(.fileWriteUnknown, userInfo: [NSFilePathErrorKey: url.path])
        }
    }
}
