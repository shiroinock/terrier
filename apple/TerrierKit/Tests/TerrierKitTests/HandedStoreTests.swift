import XCTest
@testable import TerrierKit

/// 資料・画像は、すべて作り物
final class HandedStoreTests: XCTestCase {
    private var tmp: URL!, root: URL!, store: HandedStore!
    private let a = "01jfa2n4w8k3m5q7r9s1000001", b = "01jfa2n4w8k3m5q7r9s1000002"
    private let fm = FileManager.default

    override func setUpWithError() throws {
        tmp = fm.temporaryDirectory.appendingPathComponent("terrier-handed-\(UUID().uuidString)")
        root = tmp.appendingPathComponent("library")
        store = HandedStore(stateDir: tmp.appendingPathComponent("state/terrier"))
        for d in ["items", "vault", "images"] { try fm.createDirectory(at: root.appendingPathComponent(d), withIntermediateDirectories: true) }
        try write(a); try write(b)
    }

    override func tearDown() { try? fm.removeItem(at: tmp) }

    private func write(_ id: String, x: String = "x:\n  source: api\n  state: active\n", in folder: String = "items") throws {
        try "---\nid: \(id)\ntitle: 見本\nurl: https://x.com/mihon/status/1\n\(x)---\n## 本文\n\n作り物\n"
            .write(to: root.appendingPathComponent("\(folder)/\(id)-a.md"), atomically: true, encoding: .utf8)
    }

    private func source(_ id: String, _ path: String? = nil, _ pictures: [URL] = []) -> HandedStore.Source {
        .init(id: id, path: path ?? "items/\(id)-a.md", pictures: pictures)
    }

    private func mode(_ u: URL) throws -> Int { try XCTUnwrap(fm.attributesOfItem(atPath: u.path)[.posixPermissions] as? Int) }
    private var all: [String: String] { [a: "items/\(a)-a.md", b: "items/\(b)-a.md"] }

    func testACopyIsForThisUserOnly() throws {
        let picture = root.appendingPathComponent("images/27d405c9abbaafe9c85e-900x600.jpg")
        try Data("x".utf8).write(to: picture)
        XCTAssertEqual(try store.put(root: root, [source(a, nil, [picture])]), [a])
        let folder = store.dir.appendingPathComponent(a)
        // この名前は CLI(internal/handed と internal/show)が読む
        XCTAssertEqual(try fm.contentsOfDirectory(atPath: folder.path).sorted(), ["27d405c9abbaafe9c85e-900x600.jpg", "item.md", "root"])
        XCTAssertEqual(try String(contentsOf: folder.appendingPathComponent("root"), encoding: .utf8), root.path)
        XCTAssertEqual(try mode(store.dir), 0o700)
        XCTAssertEqual(try mode(folder), 0o700)
        for n in try fm.contentsOfDirectory(atPath: folder.path) { XCTAssertEqual(try mode(folder.appendingPathComponent(n)), 0o600, n) }
        // もう一度渡すと、新しい中身に替わる
        try write(a, x: "x:\n  source: api\n  state: removed\n")
        XCTAssertEqual(try store.put(root: root, [source(a), source(b)]), [b])
        XCTAssertTrue(try String(contentsOf: folder.appendingPathComponent("item.md"), encoding: .utf8).contains("removed"))
        XCTAssertEqual(try fm.contentsOfDirectory(atPath: store.dir.path).sorted(), [a, b], "書きかけを残さない")
    }

    func testOnlyItemsOfTheLibraryAreCopied() throws {
        try write(b, in: "vault")
        try fm.createSymbolicLink(at: root.appendingPathComponent("items/link.md"), withDestinationURL: root.appendingPathComponent("vault/\(b)-a.md"))
        for path in ["vault/\(b)-a.md", "items/../vault/\(b)-a.md", "items/link.md", "../library/vault/\(b)-a.md", "items/none.md", "items/\(a)-a.md"] {
            XCTAssertThrowsError(try store.put(root: root, [source(a), source(b, path)]), path)
            XCTAssertEqual(try fm.contentsOfDirectory(atPath: store.dir.path), [], "一部だけを残さない: \(path)")
        }
        XCTAssertThrowsError(try store.put(root: root, [source("../x", "items/\(a)-a.md")]))
        XCTAssertEqual(try store.put(root: root, [source(a, nil, [root.appendingPathComponent("images/none.jpg")])]), [a], "消えた画像は除いて渡す")
    }

    func testCopiesGoAfterAWeek() throws {
        try store.put(root: root, [source(a), source(b)])
        let old = store.dir.appendingPathComponent(a + "/item.md")
        try fm.setAttributes([.modificationDate: Date().addingTimeInterval(-HandedStore.life - 1)], ofItemAtPath: old.path)
        store.expire()
        XCTAssertEqual(store.ids(), [b])
    }

    func testCopiesFollowTheLibrary() throws {
        func sweep(_ paths: [String: String]? = nil, root r: URL? = nil) { store.sweep(root: r ?? root, ids: store.ids(), paths: paths ?? all) }
        try store.put(root: root, [source(a), source(b)])
        sweep()
        sweep([:], root: tmp.appendingPathComponent("別の置き場"))
        XCTAssertEqual(store.ids(), [a, b], "別の置き場の索引では消さない")
        try write(a, x: "x:\n  state: active\nstatus: archived\n")
        sweep()
        XCTAssertEqual(store.ids(), [a, b], "人が直しただけなら残す")
        try write(a, x: "x:\n  state: unavailable\n")   // rescan・purge
        sweep()
        XCTAssertEqual(store.ids(), [b])
        try write(b, x: "")                                // purge --all
        sweep()
        XCTAssertEqual(store.ids(), [])
        // もともと投稿の中身が無い資料は、直しても消さない
        try store.put(root: root, [source(b)])
        try write(b, x: "status: archived\n")
        sweep()
        XCTAssertEqual(store.ids(), [b])
    }

    func testOnlyAnItemWhoseFileIsGoneIsTakenForDeleted() throws {
        try store.put(root: root, [source(a), source(b)])
        let file = root.appendingPathComponent("items/\(b)-a.md"), away = root.appendingPathComponent("items/.\(b)-a.md.icloud")
        try fm.moveItem(at: file, to: away)
        store.sweep(root: root, ids: [a, b], paths: [a: all[a]!])
        XCTAssertEqual(store.ids(), [a, b], "iCloud から落ちていないだけ")
        try fm.removeItem(at: away)
        store.sweep(root: root, ids: [a], paths: [a: all[a]!])
        XCTAssertEqual(store.ids(), [a, b], "調べていない写しには触らない")
        store.sweep(root: root, ids: [a, b], paths: [a: all[a]!])
        XCTAssertEqual(store.ids(), [a])
        try fm.moveItem(at: root.appendingPathComponent("items"), to: root.appendingPathComponent("x"))
        store.sweep(root: root, ids: [a], paths: [:])
        XCTAssertEqual(store.ids(), [a], "置き場が見えないだけのとき、消えたことにしない")
    }
}
