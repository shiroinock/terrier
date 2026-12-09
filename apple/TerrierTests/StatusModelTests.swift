import Foundation
import XCTest
import TerrierKit
@testable import Terrier

@MainActor
final class StatusModelTests: XCTestCase {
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
        // 退避した版が「混ぜられなかった版」に出る。索引にはまだ残る行は隠す
        XCTAssertEqual(s.copies.count, 1)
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
}
