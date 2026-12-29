import Foundation

public enum ScrapbookError: Error, Equatable, CustomStringConvertible {
    case emptyTitle
    case duplicateTitle(String)
    case noRoot

    public var description: String {
        switch self {
        case .emptyTitle: return "スクラップブックの名前が空"
        case .duplicateTitle(let t): return "同じ名前のコレクションがある: \(t)"
        case .noRoot: return "置き場のフォルダが見つからない(動かした・名前を変えた?)"
        }
    }
}

/// スクラップブック(`kind: scrapbook` のコレクション)を作る。
/// 資料を入れるのは、資料の `collections` を直す `ItemStore.save`(1 件を複数に入れられる)。
public enum ScrapbookStore {
    /// 新しいファイル `collections/<ULID>-<名前>.md` を書く。索引に載るのは、次に CLI が索引を作ったとき。
    /// CLI は題でもコレクションを指せるので、同じ題は作らない。索引は遅れて追いつくので、ファイルを見て確かめる。
    /// ファイルを読むので、メインの外で呼ぶ。
    public static func create(root: URL, title: String, now: Date = Date()) throws -> CollectionRow {
        // 制御文字は YAML に書けず、CLI が読めないファイルになるので落とす
        let visible = String(String.UnicodeScalarView(title.unicodeScalars.map { $0.properties.isWhitespace ? " " : $0 }
            .filter { $0.properties.generalCategory != .control }))
        let title = visible.split(separator: " ").joined(separator: " ").precomposedStringWithCanonicalMapping
        guard !title.isEmpty else { throw ScrapbookError.emptyTitle }
        let fm = FileManager.default
        var isDir: ObjCBool = false
        // 無くなった置き場を、空のフォルダで作り直さない
        guard fm.fileExists(atPath: root.path, isDirectory: &isDir), isDir.boolValue else { throw ScrapbookError.noRoot }
        let dir = root.appendingPathComponent("collections")
        for name in (try? fm.contentsOfDirectory(atPath: dir.path)) ?? [] where name.hasSuffix(".md") {
            guard let text = try? String(contentsOf: dir.appendingPathComponent(name), encoding: .utf8),
                  let t = MarkdownFile(parsing: text)?.scalar("title") else { continue }
            if t.precomposedStringWithCanonicalMapping == title { throw ScrapbookError.duplicateTitle(title) }
        }
        let id = ULID.make(now)
        let slug = FileSlug.make(title)
        let path = "collections/" + id + (slug.isEmpty ? "" : "-" + slug) + ".md"
        let url = try ItemStore.resolve(root: root, path: path)
        let stamp = ItemStore.iso(now)
        let text = """
        ---
        id: \(id)
        type: collection
        title: \(MarkdownFile.format(title))
        kind: scrapbook
        parents: []
        order: 0
        sort: added_desc
        url: null
        created: \(stamp)
        updated: \(stamp)
        ---

        """
        if !fm.fileExists(atPath: dir.path) { try fm.createDirectory(at: dir, withIntermediateDirectories: false) }
        var thrown: Error?
        var coordError: NSError?
        NSFileCoordinator(filePresenter: nil).coordinate(writingItemAt: url, options: [], error: &coordError) { u in
            do { try Data(text.utf8).write(to: u, options: .atomic) } catch { thrown = error }
        }
        if let e = thrown ?? coordError { throw e }
        return CollectionRow(id: id, path: path, title: title, kind: "scrapbook", order: 0, parents: [], excerpt: "")
    }
}

/// 小文字の ULID(26 字。CLI の internal/ulid と同じ形)
enum ULID {
    private static let alphabet = Array("0123456789abcdefghjkmnpqrstvwxyz")

    static func make(_ date: Date) -> String {
        var ms = UInt64(max(0, date.timeIntervalSince1970 * 1000))
        var time = [Character](repeating: "0", count: 10)
        for i in stride(from: 9, through: 0, by: -1) { time[i] = alphabet[Int(ms & 31)]; ms >>= 5 }
        var rng = SystemRandomNumberGenerator()
        return String(time) + String((0..<16).map { _ in alphabet[Int.random(in: 0..<32, using: &rng)] })
    }
}

/// 題をファイル名の一部にする(CLI の internal/slug と同じ規則)
enum FileSlug {
    static func make(_ s: String) -> String {
        var out = ""
        var n = 0
        var lastDash = false
        for u in s.precomposedStringWithCanonicalMapping.unicodeScalars {
            if u.properties.generalCategory == .control || u.properties.isWhitespace || "/:\\?*\"<>|".unicodeScalars.contains(u) {
                if !lastDash && !out.isEmpty { out += "-"; lastDash = true; n += 1 }
            } else {
                out.unicodeScalars.append(u); lastDash = false; n += 1
            }
            if n >= 40 { break }
        }
        return out.trimmingCharacters(in: CharacterSet(charactersIn: "-."))
    }
}
