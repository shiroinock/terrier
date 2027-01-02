import XCTest
@testable import TerrierKit

/// PDF を保存できなかった旧バージョンが、PDF の URL に 4 回失敗して残した clip の「取り直しの依頼」。
///
/// 旧バージョンは PDF を受け取ると `capture.error` に `HTML ではない(application/pdf)` と書き、
/// 4 回目の失敗(`attempts: 4`)で自動の取り直しをやめた。いまの CLI は、アプリが
/// `inbox/retry-pdf-<資料の id>-<attempts>.request`(空のファイル)を置いたときだけ、1 回だけ取り直す
/// (CLI 側の受け入れテストは `cli/internal/ingest/pdf_retry_test.go`)。
///
/// ここでは、アプリ側の 3 つを確かめる。
/// - `CaptureFailure.canRetryPDF`: 依頼できる資料か(依頼を置いたあとも true)
/// - `CaptureFailure.pdfRetryPending`: いまの `attempts` の依頼のファイルが置いてあるか
/// - `CaptureFailure.requestPDFRetry(root:)`: 依頼のファイルを置く
///
/// 使うのは一時フォルダに作ったライブラリだけ。ネットワークにも、実際のライブラリにも触らない。
final class PDFRetryTests: XCTestCase {
    /// 一時フォルダ。この下に `vault`(ライブラリのルート)だけを作る。`vault` の外に書かれたファイルも見つけるために 1 つ上を持つ
    var base: URL!
    var root: URL!

    let ulid = "01hx2kq8w3e5r7t9y1v3j5m7pa"
    let pdfError = "HTML ではない(application/pdf)"
    let itemPath = "items/clip/2026/11/old-pdf.md"

    override func setUpWithError() throws {
        base = FileManager.default.temporaryDirectory.appendingPathComponent("terrier-pdfretry-\(UUID().uuidString)")
        root = base.appendingPathComponent("vault")
        try FileManager.default.createDirectory(at: root.appendingPathComponent("inbox"), withIntermediateDirectories: true)
    }

    override func tearDownWithError() throws { try? FileManager.default.removeItem(at: base) }

    // MARK: - ヘルパー

    /// 旧バージョンが残した形の資料を書き、索引の 1 行にあたる `Item` を返す。
    /// `error` が nil なら `error: null`、`attempts` が nil なら `attempts` の行を書かない。
    @discardableResult
    func writeItem(id: String? = nil, type: String = "clip", state: String = "failed", error: String? = "HTML ではない(application/pdf)",
                   attempts: Int? = 4) throws -> Item {
        let id = id ?? ulid
        let errLine = error.map { "\"" + $0.replacingOccurrences(of: "\\", with: "\\\\").replacingOccurrences(of: "\"", with: "\\\"") + "\"" } ?? "null"
        var src = "---\n"
        // 資料の id は索引(Item)から渡る。不正な id のケースでも frontmatter が壊れないよう、ファイルには安全な id を書く
        src += "id: \(ulid)\n"
        src += "type: \(type)\n"
        src += "title: 旧バージョンで失敗した PDF\n"
        src += "url: \"https://example.invalid/paper\"\n"
        src += "status: inbox\n"
        src += "collections: []\n"
        src += "tags: []\n"
        src += "created: 2026-11-01T09:00:00+09:00\n"
        src += "updated: 2026-11-02T09:10:00+09:00\n"
        src += "capture:\n"
        src += "  state: \(state)\n"
        src += "  at: 2026-11-02T09:10:00+09:00\n"
        src += "  error: \(errLine)\n"
        if let attempts { src += "  attempts: \(attempts)\n" }
        src += "---\n## メモ\n\n人が書いたメモ\n"
        let url = root.appendingPathComponent(itemPath)
        try FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        try src.write(to: url, atomically: true, encoding: .utf8)
        return Item(id: id, path: itemPath, type: type, title: "旧バージョンで失敗した PDF", url: "https://example.invalid/paper", captureState: state)
    }

    /// `IngestStatus.failures` が返す 1 件。
    func failure(_ item: Item, file: StaticString = #filePath, line: UInt = #line) throws -> CaptureFailure {
        let all = IngestStatus.failures(root: root, items: [item])
        XCTAssertEqual(all.count, 1, "失敗の一覧に 1 件だけ出るはず", file: file, line: line)
        return try XCTUnwrap(all.first, file: file, line: line)
    }

    /// 一時フォルダの下にある、すべてのファイルとフォルダ(`base` からの相対パス)。
    func tree() -> Set<String> {
        let prefix = base.resolvingSymlinksInPath().path + "/"
        var out = Set<String>()
        let e = FileManager.default.enumerator(at: base, includingPropertiesForKeys: nil)
        while let u = e?.nextObject() as? URL {
            let p = u.resolvingSymlinksInPath().path
            out.insert(p.hasPrefix(prefix) ? String(p.dropFirst(prefix.count)) : p)
        }
        return out
    }

    /// `inbox/` の直下にある依頼のファイルの名前。
    func requests() -> [String] {
        ((try? FileManager.default.contentsOfDirectory(atPath: root.appendingPathComponent("inbox").path)) ?? [])
            .filter { $0.hasSuffix(".request") }.sorted()
    }

    func size(_ rel: String) throws -> Int {
        let a = try FileManager.default.attributesOfItem(atPath: root.appendingPathComponent(rel).path)
        return try XCTUnwrap((a[.size] as? NSNumber)?.intValue)
    }

    func itemText() throws -> String { try String(contentsOf: root.appendingPathComponent(itemPath), encoding: .utf8) }

    // MARK: - 依頼できる資料

    func testOldFailedPDFClipCanBeRetried() throws {
        for attempts in [4, 5, 12] {
            let f = try failure(try writeItem(attempts: attempts))
            XCTAssertEqual(f.error, pdfError)
            XCTAssertTrue(f.canRetryPDF, "attempts \(attempts) の旧バージョンの PDF の失敗は、依頼できる")
            XCTAssertFalse(f.pdfRetryPending, "依頼のファイルが無いうちは、依頼済みでない")
        }
        XCTAssertEqual(requests(), [], "一覧を読むだけでは、依頼のファイルを置かない")
    }

    func testRequestWritesOneEmptyFileAndBecomesPending() throws {
        let item = try writeItem()
        let before = tree()
        let text = try itemText()
        let f = try failure(item)

        try f.requestPDFRetry(root: root)

        let name = "retry-pdf-\(ulid)-4.request"
        XCTAssertEqual(requests(), [name])
        XCTAssertEqual(try size("inbox/" + name), 0, "依頼のファイルは空")
        XCTAssertEqual(tree().subtracting(before), ["vault/inbox/" + name], "依頼のファイルのほかに、何も作らない")
        XCTAssertEqual(before.subtracting(tree()), [], "何も消さない")
        XCTAssertEqual(try itemText(), text, "資料のファイルは書き換えない")

        let after = try failure(item)
        XCTAssertTrue(after.pdfRetryPending, "依頼のファイルを置いたあとは、依頼済み")
        XCTAssertTrue(after.canRetryPDF, "依頼済みでも、依頼できる資料であることは変わらない")

        // 取り込み待ちの数にも、読めなかったファイルの一覧にも入らない
        let inbox = InboxStatus.scan(root: root)
        XCTAssertEqual(inbox.pending, 0)
        XCTAssertEqual(inbox.failed, [])
    }

    func testRequestingTwiceLeavesOneEmptyFile() throws {
        let item = try writeItem()
        let first = try failure(item)
        try first.requestPDFRetry(root: root)
        let second = try failure(item)
        // 依頼済みと分かっている値からも、依頼の前に読んだ古い値からも、もう一度依頼する
        XCTAssertNoThrow(try second.requestPDFRetry(root: root), "二重の依頼はエラーにしない")
        XCTAssertNoThrow(try first.requestPDFRetry(root: root), "二重の依頼はエラーにしない")

        let name = "retry-pdf-\(ulid)-4.request"
        XCTAssertEqual(requests(), [name], "二重に依頼しても、ファイルは 1 個")
        XCTAssertEqual(try size("inbox/" + name), 0)
        XCTAssertTrue(try failure(item).pdfRetryPending)
    }

    func testRequestFileNameCarriesAttempts() throws {
        let f = try failure(try writeItem(attempts: 5))
        try f.requestPDFRetry(root: root)
        XCTAssertEqual(requests(), ["retry-pdf-\(ulid)-5.request"])
    }

    func testRequestCreatesInboxWhenMissing() throws {
        try FileManager.default.removeItem(at: root.appendingPathComponent("inbox"))
        let item = try writeItem()
        let f = try failure(item)
        XCTAssertTrue(f.canRetryPDF)
        XCTAssertFalse(f.pdfRetryPending)
        try f.requestPDFRetry(root: root)
        XCTAssertEqual(requests(), ["retry-pdf-\(ulid)-4.request"])
        XCTAssertTrue(try failure(item).pdfRetryPending)
    }

    /// CLI は、ファイル名の回数が資料の `attempts` と違う依頼を無視する。だから、古い回数の依頼のファイルが
    /// 残っていても「依頼済み」とは出さず、いまの回数で依頼し直せる。
    func testRequestForOtherAttemptsIsNotPending() throws {
        let item = try writeItem(attempts: 4)
        try Data().write(to: root.appendingPathComponent("inbox/retry-pdf-\(ulid)-3.request"))
        // ほかの資料の依頼も、この資料の依頼ではない
        try Data().write(to: root.appendingPathComponent("inbox/retry-pdf-01hx2kq8w3e5r7t9y1v3j5m7pb-4.request"))

        let f = try failure(item)
        XCTAssertTrue(f.canRetryPDF)
        XCTAssertFalse(f.pdfRetryPending, "回数の違う依頼・ほかの資料の依頼は、この資料の依頼済みにしない")

        try f.requestPDFRetry(root: root)
        XCTAssertTrue(requests().contains("retry-pdf-\(ulid)-4.request"))
        XCTAssertTrue(try failure(item).pdfRetryPending)
    }

    // MARK: - 依頼できない資料

    /// 依頼できない資料では、`canRetryPDF` も `pdfRetryPending` も false で、`requestPDFRetry` を呼んでも
    /// 一時フォルダの下に何も増えず、資料のファイルも変わらない(エラーを投げるかどうかは決めない)。
    func assertCannotRequest(_ item: Item, _ what: String, file: StaticString = #filePath, line: UInt = #line) throws {
        let before = tree()
        let text = try? itemText()
        let f = try failure(item, file: file, line: line)
        XCTAssertFalse(f.canRetryPDF, "\(what): 依頼できないはず", file: file, line: line)
        XCTAssertFalse(f.pdfRetryPending, "\(what): 依頼済みにならないはず", file: file, line: line)

        try? f.requestPDFRetry(root: root)

        XCTAssertEqual(tree(), before, "\(what): 依頼しても、ファイルを作らない・消さない", file: file, line: line)
        XCTAssertEqual(try? itemText(), text, "\(what): 資料のファイルは書き換えない", file: file, line: line)
        let again = try failure(item, file: file, line: line)
        XCTAssertFalse(again.canRetryPDF, what, file: file, line: line)
        XCTAssertFalse(again.pdfRetryPending, what, file: file, line: line)
    }

    func testOtherErrorsCannotBeRequested() throws {
        let errors: [(String, String?)] = [
            ("timeout", "Get \"http://example.invalid/paper\": context deadline exceeded (Client.Timeout exceeded while awaiting headers)"),
            ("timeout(短い文)", "timeout"),
            ("HTTP 404", "HTTP 404"),
            ("PDF 以外の形式", "HTML ではない(image/png)"),
            ("エラーの文が無い", nil),
        ]
        for (what, error) in errors {
            try assertCannotRequest(try writeItem(error: error), what)
        }
    }

    func testItemsStillBeingRetriedCannotBeRequested() throws {
        // attempts が 3 以下のうちは、CLI が自動で取り直している
        for attempts in [1, 2, 3] {
            try assertCannotRequest(try writeItem(attempts: attempts), "attempts \(attempts)(自動の取り直しの途中)")
        }
        // 回数が読めないと、依頼のファイルの名前を作れない
        try assertCannotRequest(try writeItem(attempts: nil), "attempts が書かれていない")
    }

    func testNonFailedStateAndNonClipCannotBeRequested() throws {
        try assertCannotRequest(try writeItem(state: "pending"), "capture.state が failed でない")
        try assertCannotRequest(try writeItem(type: "video"), "clip でない")
    }

    func testUnreadableItemCannotBeRequested() throws {
        let gone = Item(id: ulid, path: "items/clip/2026/11/none.md", type: "clip", title: "無い", captureState: "failed")
        try assertCannotRequest(gone, "資料のファイルが読めない")
    }

    func testInvalidIDsCannotBeRequested() throws {
        let bad = [
            ulid.uppercased(),                       // 大文字の ULID
            String(ulid.dropLast()),                 // 25 文字
            ulid + "a",                              // 27 文字
            "",                                      // 空
            "../../escaped-0123456789abc",           // フォルダの外を指す(26 文字)
            "../" + ulid,
            ulid + "/../x",
            "01hx2kq8w3e5r7t9y1v3/5m7pa",            // 26 文字だが / を含む
            "01hx2kq8w3e5r7t9y1v3 5m7pa",            // 空白
            "01hx2kq8w3e5r7t9y1v3-5m7pa",            // 記号
            "01hx2kq8w3e5r7t9y1v3j5m7p\n",           // 末尾が改行
            ulid + "\n",
            "01hx2kq8w3e5r7t9y1v3j5m7pé",            // ASCII でない文字
        ]
        for id in bad {
            try assertCannotRequest(try writeItem(id: id), "不正な id \(String(reflecting: id))")
        }
        XCTAssertEqual(requests(), [])
        XCTAssertEqual(try FileManager.default.contentsOfDirectory(atPath: base.path), ["vault"], "ライブラリの外に何も書かない")
    }
}
