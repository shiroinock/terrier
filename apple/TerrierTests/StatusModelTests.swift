import Foundation
import XCTest
import TerrierKit
@testable import Terrier

@MainActor
final class StatusModelTests: XCTestCase {
    func testSyncStatus() throws {
        func read(_ extra: String) throws -> Manifest.XSync? {
            let json = #"{"version":1,"generation":2,"built_at":"now","counts":{},"files":{}"# + extra + "}"
            return try JSONDecoder().decode(Manifest.self, from: Data(json.utf8)).x
        }
        XCTAssertNil(try read(""))
        let old = try XCTUnwrap(read(#","x":{"connected":true,"last_run":"yesterday","last_error":"credits"}"#))
        XCTAssertNil(old.lastSuccess)
        XCTAssertNil(old.consecutiveFailures)
        XCTAssertEqual(StatusModel.syncError(old), "X の利用残高不足または支出上限")
        let x = try XCTUnwrap(read(#","x":{"connected":true,"last_success":"before","consecutive_failures":2,"last_failure":"seen_dataless","last_failure_at":"now"}"#))
        XCTAssertEqual(x.lastSuccess, "before")
        XCTAssertEqual(x.consecutiveFailures, 2)
        XCTAssertEqual(StatusModel.syncError(x), "iCloud から x-seen.tsv を取り寄せられない (EDEADLK)（now）")
    }

    func testSidebarXFailuresAndIngestIssues() throws {
        // 本文の累計と今回分、受付箱の現在件数と記録値を区別する。
        let cases: [(x: String, failures: Int, issues: Int)] = [
            (#"{"connected":true,"consecutive_failures":1}"#, 1, 6),
            (#"{"connected":true,"consecutive_failures":7}"#, 7, 6),
            (#"{"connected":false,"consecutive_failures":7}"#, 0, 5),
            (#"{"connected":true,"last_error":"credits"}"#, 0, 5),
            (#"{"connected":true,"consecutive_failures":0,"last_failure":"timeout"}"#, 0, 5),
            (#"{"connected":true,"consecutive_failures":-2}"#, 0, 5),
            ("null", 0, 5)
        ]
        for row in cases {
            let json = """
            {"version":1,"generation":2,"built_at":"now","counts":{},"files":{},
             "ingest":{"capture_failed_total":3,"capture_failed_this_run":1,"inbox_failed":9},
             "x":\(row.x)}
            """
            let manifest = try JSONDecoder().decode(Manifest.self, from: Data(json.utf8))
            XCTAssertEqual(StatusModel.xFailureCount(manifest), row.failures, row.x)
            XCTAssertEqual(StatusModel.ingestIssueCount(manifest, inboxFailed: 2), row.issues, row.x)
        }
    }

    func testSidebarIngestIssuesWithoutIngestHistory() throws {
        let json = """
        {"version":1,"generation":2,"built_at":"now","counts":{},"files":{},
         "x":{"connected":true,"consecutive_failures":4}}
        """
        let manifest = try JSONDecoder().decode(Manifest.self, from: Data(json.utf8))
        XCTAssertEqual(StatusModel.xFailureCount(manifest), 4)
        XCTAssertEqual(StatusModel.ingestIssueCount(manifest, inboxFailed: 0), 1)
        XCTAssertEqual(StatusModel.xFailureCount(nil), 0)
        XCTAssertEqual(StatusModel.ingestIssueCount(nil, inboxFailed: 3), 3)
        XCTAssertEqual(StatusModel.ingestIssueCount(nil, inboxFailed: 0), 0)
    }

    var root: URL!

    override func setUpWithError() throws {
        root = FileManager.default.temporaryDirectory.appendingPathComponent("terrier-status-\(UUID().uuidString)")
        for d in ["items/a", "conflicts", "inbox/failed"] {
            try FileManager.default.createDirectory(at: root.appendingPathComponent(d), withIntermediateDirectories: true)
        }
        let r = root!
        addTeardownBlock { try? FileManager.default.removeItem(at: r) }
    }

    func doc(id: String = "01A", title: String, tags: [String] = [], body: String, updated: String = "2026-12-01T00:00:00+09:00") -> String {
        "---\nid: \(id)\ntitle: \(title)\nstatus: inbox\ntags: [\(tags.joined(separator: ", "))]\nupdated: \(updated)\n---\n\(body)\n"
    }

    func put(_ rel: String, _ s: String) throws { try s.write(to: root.appendingPathComponent(rel), atomically: true, encoding: .utf8) }
    func exists(_ rel: String) -> Bool { FileManager.default.fileExists(atPath: root.appendingPathComponent(rel).path) }

    func dupRow() -> ConflictRow {
        ConflictRow(itemID: "01A", kind: "duplicate-id", paths: "items/a/one.md\nitems/a/one 2.md", detail: "")
    }

    func testDuplicateRowLoadsBothSidesAndKeepsTheChosenOne() async throws {
        try put("items/a/one.md", doc(title: "一", body: "first"))
        try put("items/a/one 2.md", doc(title: "二", body: "second", updated: "2026-12-05T00:00:00+09:00"))
        let s = StatusModel()
        await s.reload(root: root, rows: [dupRow()], failed: [], mainPaths: [:])
        XCTAssertEqual(s.conflictCount, 1)
        await s.select(.row(dupRow().id), root: root)
        XCTAssertEqual(s.sides.map(\.item?.title), ["一", "二"])

        await s.resolveDuplicate(root: root, rowID: dupRow().id, keep: "items/a/one.md", mergeMeta: false)
        XCTAssertEqual(s.message?.isError, false)
        XCTAssertFalse(exists("items/a/one 2.md"))
        XCTAssertTrue(exists("items/a/one.md"))
        // 退避した版は conflicts/resolved/ に置き、「混ぜられなかった版」には出さない。索引にはまだ残る行は隠す
        XCTAssertTrue(exists("conflicts/resolved"))
        XCTAssertTrue(s.copies.isEmpty)
        XCTAssertTrue(s.visibleRows.isEmpty)
        XCTAssertNil(s.selection, "片付けた衝突の選択は外れる")
    }

    func testResolvedMarkClearsWhenTheIndexNoLongerHasTheRow() async throws {
        try put("items/a/one.md", doc(title: "一", body: "first"))
        try put("items/a/one 2.md", doc(title: "二", body: "second"))
        let s = StatusModel()
        await s.reload(root: root, rows: [dupRow()], failed: [], mainPaths: [:])
        await s.resolveDuplicate(root: root, rowID: dupRow().id, keep: "items/a/one.md", mergeMeta: false)
        await s.reload(root: root, rows: [dupRow()], failed: [], mainPaths: [:])
        XCTAssertTrue(s.visibleRows.isEmpty, "索引が追いつくまで、片付けた行は出ない")
        await s.reload(root: root, rows: [], failed: [], mainPaths: [:])
        await s.reload(root: root, rows: [dupRow()], failed: [], mainPaths: [:])
        XCTAssertEqual(s.visibleRows.count, 1, "索引から消えたあとにまた同じ衝突が出たら、出す")
    }

    func testCopyShowsMineAndTheirsAndAdopts() async throws {
        try put("items/a/one.md", doc(title: "手元", body: "mine"))
        try put("conflicts/01A-x.md", doc(title: "相手", body: "theirs"))
        let s = StatusModel()
        await s.reload(root: root, rows: [], failed: [], mainPaths: ["01A": "items/a/one.md"])
        XCTAssertEqual(s.copies.count, 1)
        await s.select(.copy("conflicts/01A-x.md"), root: root)
        XCTAssertEqual(s.sides.map(\.label), ["手元の版", "相手の版"])
        await s.adoptCopy(root: root, copy: "conflicts/01A-x.md")
        XCTAssertEqual(s.message?.isError, false)
        XCTAssertTrue(try String(contentsOf: root.appendingPathComponent("items/a/one.md"), encoding: .utf8).contains("theirs"))
        XCTAssertTrue(s.copies.isEmpty)
        XCTAssertNil(s.selection)
    }

    func testDiscardCopyKeepsMine() async throws {
        try put("items/a/one.md", doc(title: "手元", body: "mine"))
        try put("conflicts/01A-x.md", doc(title: "相手", body: "theirs"))
        let s = StatusModel()
        await s.reload(root: root, rows: [], failed: [], mainPaths: ["01A": "items/a/one.md"])
        await s.discardCopy(root: root, copy: "conflicts/01A-x.md")
        XCTAssertFalse(exists("conflicts/01A-x.md"))
        XCTAssertTrue(try String(contentsOf: root.appendingPathComponent("items/a/one.md"), encoding: .utf8).contains("mine"))
    }

    func testCopyWithoutAMainItemCanOnlyBeDiscarded() async throws {
        try put("conflicts/01Z-x.md", doc(id: "01Z", title: "孤児", body: "orphan"))
        let s = StatusModel()
        await s.reload(root: root, rows: [], failed: [], mainPaths: [:])
        await s.select(.copy("conflicts/01Z-x.md"), root: root)
        XCTAssertEqual(s.sides.map(\.label), ["相手の版"])
        await s.adoptCopy(root: root, copy: "conflicts/01Z-x.md")   // 元が無いので何もしない
        XCTAssertTrue(exists("conflicts/01Z-x.md"))
        XCTAssertEqual(s.message?.isError, true, "押しても何も起きない、にはしない。理由を出す")
    }

    func testSelectingAnotherEntryClearsThePreviousSidesAtOnce() async throws {
        try put("items/a/one.md", doc(title: "一", body: "first"))
        try put("items/a/one 2.md", doc(title: "二", body: "second"))
        try put("conflicts/01A-x.md", doc(title: "相手", body: "theirs"))
        let s = StatusModel()
        await s.reload(root: root, rows: [dupRow()], failed: [], mainPaths: ["01A": "items/a/one.md"])
        await s.select(.row(dupRow().id), root: root)
        XCTAssertEqual(s.sides.count, 2)
        let t = Task { await s.select(.copy("conflicts/01A-x.md"), root: root) }
        // 選んだ直後(読み込みの完了前)に、前の選択の版が残っていない
        await Task.yield()
        XCTAssertTrue(s.sides.allSatisfy { $0.path != "items/a/one 2.md" })
        await t.value
        XCTAssertEqual(s.sides.map(\.label), ["手元の版", "相手の版"])
        // 見つからない行を選んでも、読み込み中のままにならない
        await s.select(.row("nothing"), root: root)
        XCTAssertFalse(s.loadingSides)
        XCTAssertTrue(s.sides.isEmpty)
    }

    func testKeepingAPathThatIsNoLongerInTheRowIsRefused() async throws {
        try put("items/a/one.md", doc(title: "一", body: "first"))
        try put("items/a/one 2.md", doc(title: "二", body: "second"))
        let s = StatusModel()
        await s.reload(root: root, rows: [dupRow()], failed: [], mainPaths: [:])
        await s.resolveDuplicate(root: root, rowID: dupRow().id, keep: "items/a/one 3.md", mergeMeta: false)
        XCTAssertEqual(s.message?.isError, true)
        XCTAssertTrue(exists("items/a/one.md") && exists("items/a/one 2.md"), "どのファイルも動かさない")
    }

    func testAnOlderScanLandingLateDoesNotUndoANewerResult() async throws {
        try put("conflicts/01A-x.md", doc(title: "相手", body: "theirs"))
        let s = StatusModel()
        // 同時に 2 回読み直す。あとから始めた方が結果になる
        let a = Task { await s.reload(root: root, rows: [dupRow()], failed: [], mainPaths: [:]) }
        await Task.yield()   // a が走査に入ってから、b を始める
        let b = Task { await s.reload(root: root, rows: [], failed: [], mainPaths: [:]) }
        await a.value; await b.value
        XCTAssertTrue(s.rows.isEmpty)
    }

    func testFailedActionReportsAnErrorAndKeepsTheFiles() async throws {
        try put("items/a/one.md", doc(title: "一", body: "first"))
        // 2 つ目が無い
        let row = ConflictRow(itemID: "01A", kind: "duplicate-id", paths: "items/a/one.md\nitems/a/missing.md", detail: "")
        let s = StatusModel()
        await s.reload(root: root, rows: [row], failed: [], mainPaths: [:])
        await s.resolveDuplicate(root: root, rowID: row.id, keep: "items/a/one.md", mergeMeta: false)
        XCTAssertEqual(s.message?.isError, true)
        XCTAssertTrue(exists("items/a/one.md"))
        XCTAssertEqual(s.visibleRows.count, 1, "失敗したものは片付け済みにしない")
    }

    func testHalfFinishedResolutionRemembersWhatMovedAndCanBeRetried() async throws {
        try put("items/a/one.md", doc(title: "一", body: "first"))
        try put("items/a/two.md", doc(title: "二", body: "second"))
        // 3 つ目は無い(同期で名前が変わった、など)
        let row = ConflictRow(itemID: "01A", kind: "duplicate-id", paths: "items/a/one.md\nitems/a/two.md\nitems/a/three.md", detail: "")
        let s = StatusModel()
        await s.reload(root: root, rows: [row], failed: [], mainPaths: [:])
        await s.select(.row(row.id), root: root)
        XCTAssertEqual(s.sides.count, 3)
        await s.resolveDuplicate(root: root, rowID: row.id, keep: "items/a/one.md", mergeMeta: false)
        XCTAssertEqual(s.message?.isError, true, "失敗のメッセージは、並べ直しで消えない")
        XCTAssertFalse(exists("items/a/two.md"), "移し終えたものは移っている")
        XCTAssertEqual(s.visibleRows.count, 1, "終わっていないので、行は残す")
        XCTAssertEqual(s.sides.map(\.path), ["items/a/one.md", "items/a/three.md"], "選び直さなくても、移し終えたファイルは画面から外れる")
        // 残りを片付ける(無いファイルは、もう画面に出ていないものとして扱えないので、ここでは keep だけにして終える)
        let row2 = ConflictRow(itemID: "01A", kind: "duplicate-id", paths: "items/a/one.md\nitems/a/two.md", detail: "")
        await s.reload(root: root, rows: [row2], failed: [], mainPaths: [:])
        await s.resolveDuplicate(root: root, rowID: row2.id, keep: "items/a/one.md", mergeMeta: false)
        XCTAssertEqual(s.message?.isError, false, "移し終えたファイルは数えないので、残りが無ければ片付いたことになる")
        XCTAssertTrue(s.visibleRows.isEmpty)
    }

    func testAFailedQueryKeepsTheRowsAndShowsWhy() async throws {
        let s = StatusModel()
        await s.reload(root: root, rows: [dupRow()], failed: [], mainPaths: [:])
        s.scanFailed(token: s.beginScan(), "索引を読めなかった: locked")
        XCTAssertEqual(s.visibleRows.count, 1, "失敗を「衝突なし」に見せない")
        XCTAssertEqual(s.queryError, "索引を読めなかった: locked")
        await s.reload(root: root, rows: [dupRow()], failed: [], mainPaths: [:])
        XCTAssertNil(s.queryError, "読めたら消す")
    }

    func testAnOlderTokenLandingAfterANewerOneIsDropped() async throws {
        let s = StatusModel()
        let older = s.beginScan()
        let newer = s.beginScan()
        await s.reload(token: newer, root: root, rows: [], failed: [], copies: [], mainPaths: [:])
        await s.reload(token: older, root: root, rows: [dupRow()], failed: [], copies: [], mainPaths: [:])
        XCTAssertTrue(s.rows.isEmpty, "先に読み始めた古い結果が、あとから着いても上書きしない")
    }

    func testIngestStatusReadsInboxAndFailures() async throws {
        try put("inbox/a.json", "{}")
        try put("inbox/failed/bad.json", "x")
        try put("items/a/f.md", "---\nid: 01F\ntitle: 失敗\ncapture:\n  state: failed\n  error: HTTP 403\n  attempts: 3\n---\nb\n")
        let it = Item(id: "01F", path: "items/a/f.md", type: "clip", title: "失敗", url: "https://example.com", site: nil, status: "inbox",
                      created: "", updated: "", published: nil, thumbnail: nil, excerpt: "", captureState: "failed", watchState: nil,
                      videoID: nil, channelName: nil, duration: nil, shorts: false, tags: [])
        let s = StatusModel()
        await s.reload(root: root, rows: [], failed: [it], mainPaths: [:])
        XCTAssertEqual(s.inbox, InboxStatus(pending: 1, failed: ["bad.json"]))
        XCTAssertEqual(s.failures.first?.error, "HTTP 403")
    }

    func testLeavingForAStatusScreenIsBlockedWhileEditing() async throws {
        let tmp = FileManager.default.temporaryDirectory.appendingPathComponent("terrier-status-model-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: tmp, withIntermediateDirectories: true)
        addTeardownBlock { try? FileManager.default.removeItem(at: tmp) }
        let src = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent()
            .appendingPathComponent("TerrierKit/Tests/TerrierKitTests/Fixtures/library")
        let lib = tmp.appendingPathComponent("library")
        try FileManager.default.copyItem(at: src, to: lib)
        let m = LibraryModel(cacheDir: tmp.appendingPathComponent("cache"), defaults: UserDefaults(suiteName: "terrier-test-\(UUID().uuidString)")!,
                             env: ["TERRIER_ROOT": lib.path], configFile: nil)
        await m.reloadIndex()
        m.select(m.items.first?.id)
        await m.editor.select(root: lib, item: m.selectedItem)
        m.editor.beginEdit()
        m.editor.draft?.title += "!"
        XCTAssertTrue(m.editor.isDirty)
        m.show(.conflicts)
        XCTAssertEqual(m.screen, .items, "未保存の変更があるうちは移らない")
        m.editor.cancelEdit()
        m.show(.conflicts)
        XCTAssertEqual(m.screen, .conflicts)
        m.show(.items)
        XCTAssertEqual(m.screen, .items)
    }

    func testSelectionPointingAtAMovedFileIsClearedWhenReturningToTheList() async throws {
        let tmp = FileManager.default.temporaryDirectory.appendingPathComponent("terrier-status-sel-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: tmp, withIntermediateDirectories: true)
        addTeardownBlock { try? FileManager.default.removeItem(at: tmp) }
        let src = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent()
            .appendingPathComponent("TerrierKit/Tests/TerrierKitTests/Fixtures/library")
        let lib = tmp.appendingPathComponent("library")
        try FileManager.default.copyItem(at: src, to: lib)
        let m = LibraryModel(cacheDir: tmp.appendingPathComponent("cache"), defaults: UserDefaults(suiteName: "terrier-test-\(UUID().uuidString)")!,
                             env: ["TERRIER_ROOT": lib.path], configFile: nil)
        await m.reloadIndex()
        let item = try XCTUnwrap(m.items.first)
        m.select(item.id)
        await m.editor.select(root: lib, item: item)
        m.show(.conflicts)
        try await Task.sleep(for: .milliseconds(400))   // 画面を開いて始まる読み直しが終わるのを待つ(索引には衝突の行が無い)
        // 同じ id の別ファイルを残して、選んでいた資料のファイルを退避した(索引にはまだ古い場所が載っている)
        let other = lib.appendingPathComponent("items/dup.md")
        try FileManager.default.copyItem(at: lib.appendingPathComponent(item.path), to: other)
        let row = ConflictRow(itemID: item.id, kind: "duplicate-id", paths: "items/dup.md\n" + item.path, detail: "")
        await m.status.reload(root: lib, rows: [row], failed: [], mainPaths: [:])
        await m.status.resolveDuplicate(root: lib, rowID: row.id, keep: "items/dup.md", mergeMeta: false)
        XCTAssertEqual(m.status.message?.isError, false, m.status.message?.text ?? "no message")
        m.show(.items)
        XCTAssertEqual(m.selection, item.id, "選択は残す")
        XCTAssertEqual(m.selectedItem?.path, "items/dup.md", "一覧の行は、退避したファイルでなく、残したファイルを指す")
        XCTAssertTrue(m.items.allSatisfy { !($0.path == item.path) }, "退避したファイルを指す行は残らない")
    }

    func testRedirectsAreChainedAndAppliedToTheLocalSideOfACopy() async throws {
        try put("items/a/a.md", doc(title: "A", body: "a"))
        try put("items/a/b.md", doc(title: "B", body: "b"))
        try put("items/a/c.md", doc(title: "C", body: "c"))
        try put("conflicts/01A-x.md", doc(title: "相手", body: "theirs"))
        let r1 = ConflictRow(itemID: "01A", kind: "duplicate-id", paths: "items/a/a.md\nitems/a/b.md", detail: "")
        let s = StatusModel()
        await s.reload(root: root, rows: [r1], failed: [], mainPaths: ["01A": "items/a/a.md"])
        // A を捨てて B を残し(索引はまだ A を指す)、続けて B を捨てて C を残す
        await s.resolveDuplicate(root: root, rowID: r1.id, keep: "items/a/b.md", mergeMeta: false)
        let r2 = ConflictRow(itemID: "01A", kind: "duplicate-id", paths: "items/a/b.md\nitems/a/c.md", detail: "")
        await s.reload(root: root, rows: [r2], failed: [], mainPaths: ["01A": "items/a/a.md"])
        await s.resolveDuplicate(root: root, rowID: r2.id, keep: "items/a/c.md", mergeMeta: false)
        XCTAssertEqual(s.redirects["items/a/a.md"], "items/a/c.md", "A→B→C は A→C につなぎ直す")
        XCTAssertEqual(s.redirects["items/a/b.md"], "items/a/c.md")
        // 元の資料は、付け替えた先(C)で並べる
        await s.select(.copy("conflicts/01A-x.md"), root: root)
        XCTAssertEqual(s.sides.first?.path, "items/a/c.md")
    }

    func testPruningRedirectsKeepsWhatWasMovedWhileTheConflictRowStillListsIt() async throws {
        try put("items/a/one.md", doc(title: "一", body: "first"))
        try put("items/a/two.md", doc(title: "二", body: "second"))
        let row = ConflictRow(itemID: "01A", kind: "duplicate-id", paths: "items/a/one.md\nitems/a/two.md\nitems/a/three.md", detail: "")
        let s = StatusModel()
        await s.reload(root: root, rows: [row], failed: [], mainPaths: [:])
        await s.resolveDuplicate(root: root, rowID: row.id, keep: "items/a/one.md", mergeMeta: false)   // three が無いので、two だけ移って失敗
        // 索引の資料には先頭の 1 つ(one)しか載らない。two は載っていないが、移し終えたことは覚えている
        s.pruneRedirects { $0 == "items/a/one.md" }
        await s.select(.row(row.id), root: root)
        XCTAssertEqual(s.sides.map(\.path), ["items/a/one.md", "items/a/three.md"], "移し終えたファイルを、画面にまた出さない")
    }

    func testRedirectsStayWhileTheIndexStillListsTheMovedPathAndGoWhenItDoesNot() async throws {
        try put("items/a/one.md", doc(title: "一", body: "first"))
        try put("items/a/one 2.md", doc(title: "二", body: "second"))
        let s = StatusModel()
        await s.reload(root: root, rows: [dupRow()], failed: [], mainPaths: [:])
        await s.resolveDuplicate(root: root, rowID: dupRow().id, keep: "items/a/one.md", mergeMeta: false)
        XCTAssertEqual(s.redirects["items/a/one 2.md"], "items/a/one.md")
        s.pruneRedirects { _ in true }    // 新しい世代でも、古い並びで作られた索引なら、まだ載っている
        XCTAssertFalse(s.redirects.isEmpty)
        s.pruneRedirects { _ in false }   // 片付けを映した索引
        XCTAssertTrue(s.redirects.isEmpty, "あとから同じ名前のファイルができても、付け替えない")
    }

    func testAnActionFinishingAfterTheRootChangedDoesNotTouchTheNewState() async throws {
        try put("items/a/one.md", doc(title: "一", body: "first"))
        try put("items/a/one 2.md", doc(title: "二", body: "second"))
        let s = StatusModel()
        await s.reload(root: root, rows: [dupRow()], failed: [], mainPaths: [:])
        let t = Task { await s.resolveDuplicate(root: root, rowID: dupRow().id, keep: "items/a/one.md", mergeMeta: false) }
        await Task.yield()
        s.reset()   // 片付けの途中で置き場が替わった
        await t.value
        XCTAssertTrue(s.redirects.isEmpty)
        XCTAssertNil(s.message)
        XCTAssertFalse(s.busy)
    }

    func testTheSelectedSidesFollowTheFilesOnTheNextRefresh() async throws {
        try put("items/a/one.md", doc(title: "一", body: "first"))
        try put("items/a/one 2.md", doc(title: "二", body: "second"))
        let s = StatusModel()
        await s.reload(root: root, rows: [dupRow()], failed: [], mainPaths: [:])
        await s.select(.row(dupRow().id), root: root)
        XCTAssertEqual(s.sides.first?.item?.body.contains("first"), true)
        try put("items/a/one.md", doc(title: "一", body: "changed elsewhere"))
        await s.reload(root: root, rows: [dupRow()], failed: [], mainPaths: [:])
        XCTAssertEqual(s.sides.first?.item?.body.contains("changed elsewhere"), true, "見ている版は、置き場の今の中身に合わせる")
    }

    func testACopyActionFinishingAfterTheRootChangedDoesNotTouchTheNewState() async throws {
        try put("items/a/one.md", doc(title: "手元", body: "mine"))
        try put("conflicts/01A-x.md", doc(title: "相手", body: "theirs"))
        let s = StatusModel()
        await s.reload(root: root, rows: [], failed: [], mainPaths: ["01A": "items/a/one.md"])
        let t = Task { await s.discardCopy(root: root, copy: "conflicts/01A-x.md") }
        await Task.yield()
        s.reset()
        await t.value
        XCTAssertTrue(s.copies.isEmpty, "古い置き場の一覧を、新しい置き場の状態に入れない")
        XCTAssertNil(s.message)
    }

    func testLongNonASCIINamesStayUnderTheFileNameLimit() throws {
        try put("items/a/one.md", doc(id: String(repeating: "あ", count: 80), title: "一", body: "first"))
        try put("items/a/two.md", doc(id: String(repeating: "あ", count: 80), title: "二", body: "second"))
        let moved = try ConflictStore.resolveDuplicate(root: root, keep: "items/a/one.md", drop: "items/a/two.md", mergeMeta: false,
                                                       device: String(repeating: "端", count: 80))
        XCTAssertLessThanOrEqual(URL(fileURLWithPath: moved).lastPathComponent.utf8.count, 255)
        XCTAssertTrue(exists(moved))
    }
}
