import Foundation

public enum ScrapbookError: Error, Equatable, CustomStringConvertible {
    case emptyTitle
    case duplicateTitle(String)

    public var description: String {
        switch self {
        case .emptyTitle: return "スクラップブックの名前が空"
        case .duplicateTitle(let t): return "同じ名前のコレクションがある: \(t)"
        }
    }
}

/// スクラップブック(`kind: scrapbook` のコレクション)を作る。
/// 資料を入れるのは、資料の `collections` を直す `ItemStore.save`(1 件を複数に入れられる)。
public enum ScrapbookStore {
    /// 新しいファイル `collections/<ULID>-<名前>.md` を書く。索引に載るのは、次に CLI が索引を作ったとき。
    /// - Parameter existing: いまあるコレクションの題。CLI は題でもコレクションを指せるので、同じ題は作らない
    public static func create(root: URL, title: String, existing: [String], now: Date = Date()) throws -> CollectionRow {
        let title = title.components(separatedBy: .whitespacesAndNewlines).filter { !$0.isEmpty }.joined(separator: " ")
            .precomposedStringWithCanonicalMapping
        guard !title.isEmpty else { throw ScrapbookError.emptyTitle }
        guard !existing.contains(where: { $0.precomposedStringWithCanonicalMapping == title }) else {
            throw ScrapbookError.duplicateTitle(title)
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
        try FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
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
