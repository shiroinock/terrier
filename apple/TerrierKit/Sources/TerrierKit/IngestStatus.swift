import Foundation

/// 本文の取得に失敗した資料 1 件(frontmatter の `capture` ブロックから読む)。
public struct CaptureFailure: Identifiable, Hashable, Sendable {
    public var id: String
    public var title: String
    public var url: String?
    public var error: String
    public var attempts: Int?
    public var at: String?
    /// 取り直しを使い切った。失敗は最初の 1 回と、取り直し 3 回(5 分 → 1 時間 → 1 日)で最大 4 回数える(CLI の `maxRetries` = 3)。
    /// 数えられなければ、あきらめたものとして扱う
    public static let maxRetries = 3
    public var gaveUp: Bool { (attempts ?? Self.maxRetries + 1) > Self.maxRetries }
}

/// 受付箱(`inbox/`)の様子。ファイルの名前だけを数える(中身は読まない)。
public struct InboxStatus: Equatable, Sendable {
    /// 取り込み待ちのファイル(`inbox/` の直下)
    public var pending: Int
    /// 読めなくて `inbox/failed/` に寄せられたファイルの名前
    public var failed: [String]

    public init(pending: Int, failed: [String]) { self.pending = pending; self.failed = failed }

    public static func scan(root: URL) -> InboxStatus {
        let fm = FileManager.default
        func names(_ dir: String) -> [String] {
            ((try? fm.contentsOfDirectory(atPath: root.appendingPathComponent(dir).path)) ?? []).filter { !$0.hasPrefix(".") }.sorted()
        }
        let top = names("inbox").filter { n in
            var isDir: ObjCBool = false
            return fm.fileExists(atPath: root.appendingPathComponent("inbox/" + n).path, isDirectory: &isDir) && !isDir.boolValue
        }
        return InboxStatus(pending: top.count, failed: names("inbox/failed"))
    }
}

public enum IngestStatus {
    /// 失敗した資料のファイルから、エラーの文と試した回数を読む。読めないものは、文を空にして返す。
    public static func failures(root: URL, items: [Item]) -> [CaptureFailure] {
        items.map { it in
            var f = CaptureFailure(id: it.id, title: it.title, url: it.url, error: "", attempts: nil, at: nil)
            if let url = try? ItemStore.resolve(root: root, path: it.path),
               let text = try? String(contentsOf: url, encoding: .utf8), let md = MarkdownFile(parsing: text) {
                f.error = md.nested("capture", "error") ?? ""
                f.attempts = md.nested("capture", "attempts").flatMap { Int($0) }
                f.at = md.nested("capture", "at")
            }
            return f
        }
    }
}
