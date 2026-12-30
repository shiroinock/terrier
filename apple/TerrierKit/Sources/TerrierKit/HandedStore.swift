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
            for p in it.pictures {
                // 画像の写しは、ここまでのあいだに消えることがある(上限の整理・CLI)。取れなかった画像と同じに、除いて渡す
                guard let picture = try? Data(contentsOf: p) else { continue }
                try Self.write(picture, to: tmp.appendingPathComponent(p.lastPathComponent))
            }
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
                func isOld(_ folder: URL) -> Bool { age(folder.appendingPathComponent("item.md")).map { $0 >= Self.life } ?? true }
                guard isOld(u) else { continue }
                // 見たあとに新しい写しに替わっているかもしれないので、よけてから見直す
                let aside = scratch()
                guard (try? fm.moveItem(at: u, to: aside)) != nil else { continue }
                if !isOld(aside), (try? fm.moveItem(at: aside, to: u)) != nil { continue }
                try? fm.removeItem(at: aside)
            } else if name.hasPrefix("."), name.hasSuffix(".tmp"), let a = age(u), a >= 3600 {
                try? fm.removeItem(at: u)
            }
        }
    }

    /// 置き場から消えた資料と、投稿の中身が消えた資料の写しを消す。別の置き場から写したものは、7 日まで残す。
    /// - Parameters:
    ///   - ids: 索引で調べた写しの ID。調べたあとに増えた写しには触らない
    ///   - paths: そのうち索引にあった資料の、置き場からの相対パス
    public func sweep(root: URL, ids: [String], paths: [String: String]) {
        let mine = ids.filter { (try? String(contentsOf: copy($0, "root"), encoding: .utf8)) == root.path }
        let missing = Set(mine.filter { paths[$0] == nil })
        // 索引に無くても、iCloud から落ちていないだけのことがある。ファイルも無いときだけ、消えたとみなす
        if !missing.isEmpty, let there = Self.find(missing, in: root) { drop(Array(missing.subtracting(there))) }
        for id in mine {
            guard let path = paths[id], let was = try? Data(contentsOf: copy(id, "item.md")), Self.isPost(was) == true,
                  let from = try? Self.file(root: root, Source(id: id, path: path, pictures: [])),
                  let now = try? Self.read(from), Self.isPost(now) == false else { continue }
            drop([id])
        }
    }

    // MARK: 中

    private static let onlyMe: [FileAttributeKey: Any] = [.posixPermissions: 0o700]

    private func copy(_ id: String, _ name: String) -> URL { dir.appendingPathComponent(id).appendingPathComponent(name) }

    /// 投稿の中身があるか(`purge --all` は x の欄ごと消し、ほかは「unavailable」にする)。読めなければ nil
    private static func isPost(_ data: Data) -> Bool? {
        guard let f = String(data: data, encoding: .utf8).flatMap(MarkdownFile.init(parsing:)) else { return nil }
        return f.front.contains { $0.hasPrefix("x:") } && f.nested("x", "state") != "unavailable"
    }

    /// items/ にファイルのある資料の ID(落ちていないものの `.<名前>.icloud` も)。全部は見られなかったら nil
    private static func find(_ ids: Set<String>, in root: URL) -> Set<String>? {
        var failed = false
        guard let e = FileManager.default.enumerator(at: root.appendingPathComponent("items"), includingPropertiesForKeys: nil,
                                                     errorHandler: { _, _ in failed = true; return false }) else { return nil }
        var found = Set<String>()
        for case let u as URL in e {
            var name = Substring(u.lastPathComponent)
            if name.hasPrefix(".") { name = name.dropFirst() }
            let id = String(name.prefix(26))
            if ids.contains(id), name.hasSuffix(".md") || name.hasSuffix(".md.icloud") { found.insert(id) }
        }
        return failed ? nil : found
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
