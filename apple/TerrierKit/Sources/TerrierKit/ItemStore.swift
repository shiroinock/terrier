import Foundation

/// 画面で直せる項目。
public struct EditableItem: Equatable, Sendable {
    public var title: String
    public var status: String          // inbox | archived
    public var tags: [String]
    public var collections: [String]
    public var watchState: String?     // unwatched | watched(動画だけ)
    public var body: String
    /// 読み込んだときの `updated`(画面に出す・一覧の重ね合わせの比較用)
    public var updated: String?

    public init(title: String, status: String, tags: [String], collections: [String], watchState: String?, body: String, updated: String? = nil) {
        self.title = title; self.status = status; self.tags = tags; self.collections = collections
        self.watchState = watchState; self.body = body; self.updated = updated
    }

    init(_ f: MarkdownFile) {
        title = f.scalar("title") ?? ""
        status = f.scalar("status") ?? "inbox"
        tags = f.list("tags")
        collections = f.list("collections")
        watchState = f.nested("watch", "state")
        body = f.body
        updated = f.scalar("updated")
    }
}

public enum SaveOutcome: Equatable, Sendable {
    /// 変えるものが無かった
    case unchanged
    /// 保存した。ほかの人の変更が入っていたら混ぜた
    case saved(merged: Bool)
    /// 本文が混ぜられなかった。手元の版を保存し、相手の版を置いた(置き場の相対パス)
    case savedWithConflict(copy: String)
}

public enum ItemStoreError: Error, Equatable, CustomStringConvertible {
    case notAnItem(String)
    case unsupported(String)
    case outsideRoot

    public var description: String {
        switch self {
        case .notAnItem(let p): return "frontmatter が読めない: \(p)"
        case .unsupported(let k): return "この形の frontmatter は直せない: \(k)"
        case .outsideRoot: return "置き場の外のファイルは直さない"
        }
    }
}

/// 資料ファイルの読み書き。書くのは変えた項目の行と本文だけで、知らない項目はそのまま残す。
/// 保存の前に読み直し、読み込んだあとにほかの人が変えていたら 3 方向マージする(設計 §5.2)。
public enum ItemStore {
    /// 読む。iCloud で落とされているファイルは、`NSFileCoordinator` が落としてから読ませる。
    public static func load(root: URL, path: String) throws -> EditableItem {
        let url = try resolve(root: root, path: path)
        let text = try coordinatedRead(url)
        guard let f = MarkdownFile(parsing: text) else { throw ItemStoreError.notAnItem(path) }
        return EditableItem(f)
    }

    /// - Parameters:
    ///   - base: 読み込んだときの値(「元」)
    ///   - mine: 画面で直した値
    ///   - device: 混ぜられなかった版の名前に入れる端末の名前
    public static func save(root: URL, path: String, base: EditableItem, mine: EditableItem,
                            now: Date = Date(), device: String = ItemStore.deviceName) throws -> SaveOutcome {
        if base.title == mine.title, base.status == mine.status, base.tags == mine.tags,
           base.collections == mine.collections, base.watchState == mine.watchState, base.body == mine.body { return .unchanged }
        let url = try resolve(root: root, path: path)
        var outcome: SaveOutcome = .unchanged
        var thrown: Error?
        var coordError: NSError?
        // 読んで直して書く(read-modify-write)ので .forMerging。落とされている iCloud のファイルも、この中の読み込みで落ちてくる
        NSFileCoordinator(filePresenter: nil).coordinate(writingItemAt: url, options: .forMerging, error: &coordError) { u in
            do {
                let text = try String(contentsOf: u, encoding: .utf8)
                guard var f = MarkdownFile(parsing: text) else { throw ItemStoreError.notAnItem(path) }
                let theirs = EditableItem(f)
                let changedMeanwhile = EditableItem(f) != EditableItem(base: base, keepingUpdatedOf: theirs)
                var conflictCopy: String?

                // 項目ごと
                let title = Merge3.value(base: base.title, mine: mine.title, theirs: theirs.title)
                let status = Merge3.value(base: base.status, mine: mine.status, theirs: theirs.status)
                let tags = Merge3.set(base: base.tags, mine: mine.tags, theirs: theirs.tags)
                let collections = Merge3.set(base: base.collections, mine: mine.collections, theirs: theirs.collections)
                let watch = Merge3.value(base: base.watchState, mine: mine.watchState, theirs: theirs.watchState)
                // 本文は行ごと
                let b = Merge3.text(base: base.body, mine: mine.body, theirs: theirs.body)
                var bodyText = b.text
                if b.conflict {
                    bodyText = mine.body
                    let stamp = Self.fileStamp(now)
                    // id は同期されたファイルの値なので、そのままはファイル名にしない(`..` や `/` で置き場の外へ出ないように)
                    // 名前が長すぎたり空になったりしないように切る(長い id で保存ごと失敗しないため)
                    let id = String(Self.safe(f.scalar("id") ?? "").prefix(64))
                    let dev = String(Self.safe(device).prefix(64))
                    let stem = "conflicts/\(id.isEmpty ? "item" : id)-\(stamp)-\(dev.isEmpty ? "device" : dev)"
                    var rel = stem + ".md"
                    var n = 2
                    while FileManager.default.fileExists(atPath: root.appendingPathComponent(rel).path) { rel = "\(stem)-\(n).md"; n += 1 }
                    conflictCopy = rel
                }

                var touched = false
                var bumpsUpdated = false   // `watch` だけを変えたときは updated を進めない(再取り込みが「手元で編集した」と見ないように)
                if title != theirs.title { f.setScalar("title", title); touched = true; bumpsUpdated = true }
                if status != theirs.status {
                    f.setScalar("status", status)
                    f.setScalar("archived", status == "archived" ? Self.iso(now) : nil, timestamp: true)
                    touched = true; bumpsUpdated = true
                }
                if tags != theirs.tags { f.setList("tags", tags); touched = true; bumpsUpdated = true }
                if collections != theirs.collections { f.setList("collections", collections); touched = true; bumpsUpdated = true }
                if watch != theirs.watchState, let w = watch {
                    guard f.setNested("watch", "state", w) else { throw ItemStoreError.unsupported("watch") }
                    f.setNested("watch", "at", w == "watched" ? Self.iso(now) : nil, timestamp: true)
                    f.setNested("watch", "by", w == "watched" ? "app" : nil)
                    touched = true
                }
                if bodyText != theirs.body { f.body = bodyText; touched = true; bumpsUpdated = true }

                if touched {
                    if bumpsUpdated { f.setScalar("updated", Self.iso(now), timestamp: true) }
                    let out = f.render()
                    // 相手の版の控えは、ほかの失敗が無いと分かってから、本体を書く直前に置く(失敗した保存に控えが残らないように)
                    if let rel = conflictCopy {
                        let dest = try Self.resolve(root: root, path: rel)
                        try FileManager.default.createDirectory(at: dest.deletingLastPathComponent(), withIntermediateDirectories: true)
                        try text.write(to: dest, atomically: true, encoding: .utf8)
                    }
                    try out.write(to: u, atomically: true, encoding: .utf8)
                }
                if let c = conflictCopy { outcome = .savedWithConflict(copy: c) }
                else if touched { outcome = .saved(merged: changedMeanwhile) }
                else { outcome = .unchanged }
            } catch {
                thrown = error
            }
        }
        if let coordError { throw coordError }
        if let thrown { throw thrown }
        return outcome
    }

    // MARK: 内部

    static func resolve(root: URL, path: String) throws -> URL {
        let url = root.appendingPathComponent(path).standardizedFileURL
        let r = root.standardizedFileURL.path
        guard url.path.hasPrefix(r + "/") else { throw ItemStoreError.outsideRoot }
        return url
    }

    private static func coordinatedRead(_ url: URL) throws -> String {
        var result: Result<String, Error> = .failure(CocoaError(.fileReadUnknown))
        var coordError: NSError?
        NSFileCoordinator(filePresenter: nil).coordinate(readingItemAt: url, options: [], error: &coordError) { u in
            result = Result { try String(contentsOf: u, encoding: .utf8) }
        }
        if let coordError { throw coordError }
        return try result.get()
    }

    /// 端末の名前(混ぜられなかった版の名前に入れる)。`Host` は呼ぶたびに引くと遅いので、1 度だけ
    public static let deviceName: String = Host.current().localizedName ?? "mac"

    public static func iso(_ d: Date) -> String {
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.timeZone = .current
        f.dateFormat = "yyyy-MM-dd'T'HH:mm:ssXXX"
        return f.string(from: d)
    }

    private static func fileStamp(_ d: Date) -> String {
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.timeZone = TimeZone(identifier: "UTC")
        f.dateFormat = "yyyyMMdd'T'HHmmss'Z'"
        return f.string(from: d)
    }

    private static func safe(_ s: String) -> String {
        let t = s.unicodeScalars.map { CharacterSet.alphanumerics.contains($0) || $0 == "-" ? Character($0) : "-" }
        return String(t).trimmingCharacters(in: CharacterSet(charactersIn: "-"))
    }
}

extension EditableItem {
    /// 入力欄の文字をタグの並びにする。カンマ(、・，)と改行で区切り、空白はタグの一部として残す。同じものは 1 つに。
    public static func parseTags(_ s: String) -> [String] {
        var seen = Set<String>()
        return s.split(whereSeparator: { ",、，\n".contains($0) })
            .map { $0.trimmingCharacters(in: .whitespaces) }
            .filter { !$0.isEmpty && seen.insert($0).inserted }
    }

    /// 「元」と「いまのファイル」を、`updated` を除いて比べるための形。
    init(base: EditableItem, keepingUpdatedOf other: EditableItem) {
        self = base
        self.updated = other.updated
    }
}
