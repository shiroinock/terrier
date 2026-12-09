import XCTest
@testable import TerrierKit

final class ConflictStoreTests: XCTestCase {
    var root: URL!

    override func setUpWithError() throws {
        root = FileManager.default.temporaryDirectory.appendingPathComponent("terrier-conf-\(UUID().uuidString)")
        for d in ["items/a", "conflicts", "inbox/failed", "inbox/done"] {
            try FileManager.default.createDirectory(at: root.appendingPathComponent(d), withIntermediateDirectories: true)
        }
    }

    override func tearDownWithError() throws { try? FileManager.default.removeItem(at: root) }

    func doc(id: String = "01A", title: String, tags: [String] = [], body: String, updated: String = "2026-12-01T00:00:00+09:00") -> String {
        "---\nid: \(id)\ntitle: \(title)\nstatus: inbox\ntags: [\(tags.joined(separator: ", "))]\nupdated: \(updated)\ncustom: keep-me\n---\n\(body)\n"
    }

    func put(_ rel: String, _ s: String) throws { try s.write(to: root.appendingPathComponent(rel), atomically: true, encoding: .utf8) }
    func read(_ rel: String) throws -> String { try String(contentsOf: root.appendingPathComponent(rel), encoding: .utf8) }
    func exists(_ rel: String) -> Bool { FileManager.default.fileExists(atPath: root.appendingPathComponent(rel).path) }

    func testCopiesListsOnlyMarkdownNewestFirst() throws {
        try put("conflicts/01A-1.md", doc(title: "古い", body: "x"))
        try put("conflicts/notes.txt", "x")
        try put("conflicts/.hidden.md", "x")
        try put("conflicts/broken.md", "no frontmatter")
        let c = ConflictStore.copies(root: root)
        XCTAssertEqual(Set(c.map(\.path)), ["conflicts/01A-1.md", "conflicts/broken.md"])
        XCTAssertEqual(c.first { $0.path == "conflicts/01A-1.md" }?.itemID, "01A")
        XCTAssertNil(c.first { $0.path == "conflicts/broken.md" }?.itemID)
    }

    func testAdoptCopyReplacesMainAndTrashesCopy() throws {
        try put("items/a/one.md", doc(title: "手元", body: "mine"))
        try put("conflicts/01A-2.md", doc(title: "相手", body: "theirs"))
        let now = Date(timeIntervalSince1970: 1_800_000_000)
        try ConflictStore.adoptCopy(root: root, main: "items/a/one.md", copy: "conflicts/01A-2.md", now: now)
        let m = try read("items/a/one.md")
        XCTAssertTrue(m.contains("title: 相手"))
        XCTAssertTrue(m.contains("theirs"))
        XCTAssertTrue(m.contains("custom: keep-me"))
        XCTAssertFalse(m.contains("updated: 2026-12-01"))
        XCTAssertFalse(exists("conflicts/01A-2.md"))
    }

    func testDiscardCopyKeepsMain() throws {
        try put("items/a/one.md", doc(title: "手元", body: "mine"))
        try put("conflicts/01A-2.md", doc(title: "相手", body: "theirs"))
        try ConflictStore.discardCopy(root: root, copy: "conflicts/01A-2.md")
        XCTAssertFalse(exists("conflicts/01A-2.md"))
        XCTAssertTrue(try read("items/a/one.md").contains("mine"))
    }

    func testCopyOperationsRefuseFilesOutsideConflicts() throws {
        try put("items/a/one.md", doc(title: "手元", body: "mine"))
        XCTAssertThrowsError(try ConflictStore.discardCopy(root: root, copy: "items/a/one.md"))
        XCTAssertThrowsError(try ConflictStore.discardCopy(root: root, copy: "conflicts/../items/a/one.md"))
        XCTAssertTrue(exists("items/a/one.md"))
    }

    func testResolveDuplicateKeepsOneAndMovesTheOtherAside() throws {
        try put("items/a/one.md", doc(title: "一", tags: ["x"], body: "first"))
        try put("items/a/one 2.md", doc(title: "二", tags: ["y"], body: "second"))
        let moved = try ConflictStore.resolveDuplicate(root: root, keep: "items/a/one.md", drop: "items/a/one 2.md", mergeMeta: false)
        XCTAssertTrue(moved.hasPrefix("conflicts/01A-"))
        XCTAssertTrue(moved.hasSuffix("-dup.md"))
        XCTAssertFalse(exists("items/a/one 2.md"))
        XCTAssertTrue(try read(moved).contains("second"))
        let kept = try read("items/a/one.md")
        XCTAssertTrue(kept.contains("first"))
        XCTAssertFalse(kept.contains("tags: [x, y]"))
    }

    func testResolveDuplicateMergeMetaUnionsTagsAndKeepsUnknownKeys() throws {
        try put("items/a/one.md", doc(title: "一", tags: ["x"], body: "first"))
        try put("items/a/one 2.md", doc(title: "二", tags: ["y", "x"], body: "second"))
        try ConflictStore.resolveDuplicate(root: root, keep: "items/a/one.md", drop: "items/a/one 2.md", mergeMeta: true)
        let kept = try ConflictStore.copies(root: root).count
        XCTAssertEqual(kept, 1)
        let item = try ItemStore.load(root: root, path: "items/a/one.md")
        XCTAssertEqual(item.tags, ["x", "y"])
        XCTAssertEqual(item.title, "一")
        XCTAssertTrue(try read("items/a/one.md").contains("custom: keep-me"))
    }

    func testResolveDuplicateTwiceInTheSameSecondKeepsBothCopies() throws {
        let now = Date(timeIntervalSince1970: 1_800_000_000)
        try put("items/a/one.md", doc(title: "一", body: "first"))
        try put("items/a/d1.md", doc(title: "二", body: "second"))
        try put("items/a/d2.md", doc(title: "三", body: "third"))
        let a = try ConflictStore.resolveDuplicate(root: root, keep: "items/a/one.md", drop: "items/a/d1.md", mergeMeta: false, now: now, device: "Mac")
        let b = try ConflictStore.resolveDuplicate(root: root, keep: "items/a/one.md", drop: "items/a/d2.md", mergeMeta: false, now: now, device: "Mac")
        XCTAssertNotEqual(a, b)
        XCTAssertTrue(try read(a).contains("second"))
        XCTAssertTrue(try read(b).contains("third"))
    }

    func testResolveDuplicateRefusesSameFileAndOutsideRoot() throws {
        try put("items/a/one.md", doc(title: "一", body: "first"))
        XCTAssertThrowsError(try ConflictStore.resolveDuplicate(root: root, keep: "items/a/one.md", drop: "items/a/one.md", mergeMeta: false))
        XCTAssertThrowsError(try ConflictStore.resolveDuplicate(root: root, keep: "items/a/one.md", drop: "../x.md", mergeMeta: false))
        XCTAssertTrue(exists("items/a/one.md"))
    }

    func testResolveDuplicateWithHostileIDStaysInConflicts() throws {
        try put("items/a/one.md", doc(title: "一", body: "first"))
        try put("items/a/two.md", doc(id: "../../evil", title: "二", body: "second"))
        let moved = try ConflictStore.resolveDuplicate(root: root, keep: "items/a/one.md", drop: "items/a/two.md", mergeMeta: false)
        XCTAssertTrue(moved.hasPrefix("conflicts/"))
        XCTAssertFalse(moved.dropFirst("conflicts/".count).contains("/"))
        XCTAssertTrue(exists(moved))
    }

    func testInboxStatus() throws {
        try put("inbox/a.json", "{}")
        try put("inbox/b.json", "{}")
        try put("inbox/.DS_Store", "")
        try put("inbox/failed/bad.json", "x")
        try put("inbox/done/ok.json", "x")
        let s = InboxStatus.scan(root: root)
        XCTAssertEqual(s.pending, 2)
        XCTAssertEqual(s.failed, ["bad.json"])
    }

    func testCaptureFailureReadsErrorAndAttempts() throws {
        try put("items/a/f.md", "---\nid: 01F\ntitle: 失敗\ncapture:\n  state: failed\n  at: 2026-12-02T03:04:05+09:00\n  error: timeout\n  attempts: 3\n---\nbody\n")
        let item = Item(id: "01F", path: "items/a/f.md", type: "clip", title: "失敗", url: "https://example.com", site: nil, status: "inbox",
                        created: "", updated: "", published: nil, thumbnail: nil, excerpt: "", captureState: "failed", watchState: nil,
                        videoID: nil, channelName: nil, duration: nil, shorts: false, tags: [])
        let gone = Item(id: "X", path: "items/a/none.md", type: "clip", title: "無い", url: nil, site: nil, status: "inbox",
                        created: "", updated: "", published: nil, thumbnail: nil, excerpt: "", captureState: "failed", watchState: nil,
                        videoID: nil, channelName: nil, duration: nil, shorts: false, tags: [])
        let f = IngestStatus.failures(root: root, items: [item, gone])
        XCTAssertEqual(f[0].error, "timeout")
        XCTAssertEqual(f[0].attempts, 3)
        XCTAssertEqual(f[1].error, "")
    }
}
