import Foundation

/// 本文の取得に失敗した資料 1 件(frontmatter の `capture` ブロックから読む)。
public struct CaptureFailure: Identifiable, Hashable, Sendable {
    public var id: String
    public var title: String
    public var url: String?
    public var error: String
    public var attempts: Int?
    public var at: String?
    /// 資料のファイルにある `capture.state`(索引より新しい。手で取り直せていれば `done`)
    public var state: String?
    /// 失敗時の回数を依頼名に含める。同じ資料への連打や同期で依頼が増えない。
    fileprivate var pdfClip = false
    public fileprivate(set) var pdfRetryPending = false
    public var canRetryPDF: Bool {
        guard pdfClip, state == "failed", let attempts, attempts > Self.maxRetries,
              id.utf8.count == 26, id.utf8.allSatisfy({ "0123456789abcdefghjkmnpqrstvwxyz".utf8.contains($0) }),
              error.hasPrefix("HTML ではない("), error.hasSuffix(")") else { return false }
        let type = error.dropFirst("HTML ではない(".count).dropLast().prefix { $0 != ";" }
        return type.trimmingCharacters(in: .whitespaces).lowercased() == "application/pdf"
    }

    private func requestURL(_ root: URL) -> URL? {
        guard canRetryPDF, let attempts else { return nil }
        return root.appendingPathComponent("inbox/retry-pdf-\(id)-\(attempts).request")
    }

    fileprivate func hasRequest(_ root: URL) -> Bool {
        guard let url = requestURL(root),
              let attrs = try? FileManager.default.attributesOfItem(atPath: url.path) else { return false }
        return attrs[.type] as? FileAttributeType == .typeRegular && (attrs[.size] as? NSNumber)?.intValue == 0
    }

    public func requestPDFRetry(root: URL) throws {
        guard let url = requestURL(root) else { throw CocoaError(.fileWriteInvalidFileName) }
        let inbox = url.deletingLastPathComponent()
        let fm = FileManager.default
        if !fm.fileExists(atPath: inbox.path) {
            try fm.createDirectory(at: inbox, withIntermediateDirectories: false)
        }
        guard try fm.attributesOfItem(atPath: inbox.path)[.type] as? FileAttributeType == .typeDirectory else {
            throw CocoaError(.fileWriteNoPermission)
        }
        do {
            try Data().write(to: url, options: .withoutOverwriting)
        } catch {
            if !hasRequest(root) { throw error }
        }
    }

    /// 手で流せるコマンド。資料の id が安全な文字だけのときだけ作る(同期されたファイルの値をシェルに渡さないため)
    public var command: String? {
        // `$` は末尾の改行にも当たるので、文字を 1 つずつ見る
        let ok = !id.isEmpty && id.unicodeScalars.count <= 64 && id.unicodeScalars.allSatisfy {
            ($0.value < 128) && (CharacterSet.alphanumerics.contains($0) || $0 == "_" || $0 == "-")
        }
        return ok ? "terrier capture \(id)" : nil
    }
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
        // CLI(`inbox.List`)が処理する .json と .txt だけを数える。失敗の理由を書いた `.error` は失敗の数に入れない
        let pending = top.filter { ["json", "txt"].contains(($0 as NSString).pathExtension.lowercased()) }
        return InboxStatus(pending: pending.count, failed: names("inbox/failed").filter { !$0.hasSuffix(".error") })
    }
}

public enum IngestStatus {
    /// 失敗した資料のファイルから、エラーの文と試した回数を読む。読めないものは、文を空にして返す。
    public static func failures(root: URL, items: [Item]) -> [CaptureFailure] {
        items.compactMap { it -> CaptureFailure? in
            var f = CaptureFailure(id: it.id, title: it.title, url: it.url, error: "", attempts: nil, at: nil, state: nil)
            if let url = try? ItemStore.resolve(root: root, path: it.path),
               let text = try? String(contentsOf: url, encoding: .utf8), let md = MarkdownFile(parsing: text) {
                f.error = md.nested("capture", "error") ?? ""
                f.attempts = md.nested("capture", "attempts").flatMap { Int($0) }
                f.at = md.nested("capture", "at")
                f.state = md.nested("capture", "state")
                f.pdfClip = it.type == "clip" && md.scalar("type") == "clip" && md.scalar("id") == it.id
                f.pdfRetryPending = f.hasRequest(root)
            }
            // 手で取り直せて、ファイルが `done` になっているものは、索引が追いつくまでの間も出さない
            return f.state == "done" ? nil : f
        }
    }
}
