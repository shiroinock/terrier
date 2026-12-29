import XCTest
@testable import TerrierKit

/// 中身はすべて作り物。新しい形と古い形を混ぜる
final class VaultLibraryTests: XCTestCase {
    private func library(_ records: [(String, String, [String: Any])], extra: (VaultStore, VaultKey, VaultStore.Writer) throws -> Void = { _, _, _ in }) throws -> VaultLibrary {
        let k = try VaultKey(vaultID: "v", master: Data(repeating: 7, count: 32))
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("vaultlib-\(UUID().uuidString)")
        addTeardownBlock { try? FileManager.default.removeItem(at: dir) }
        let env = VaultEnvelope(version: 1, vaultID: "v", kdf: "", salt: "", wrapAlgorithm: "", nonce: "", wrappedMasterKey: "", authVerifier: "")
        try VaultStore.place(JSONEncoder().encode(env), at: dir.appendingPathComponent("key.json"))
        let s = try VaultStore(dir: dir), w = VaultStore.Writer()
        try s.write(records.map { .init(id: $0.0, type: $0.1, plaintext: try JSONSerialization.data(withJSONObject: $0.2), replaces: []) }, by: w, after: s.open(k), key: k)
        try extra(s, k, w)
        return VaultLibrary(s.open(k))
    }

    func testOldAndNewShapes() throws {
        let l = try library([
            ("f1", "folder", ["name": "上のフォルダ"]),
            ("f2", "folder", ["name": "中のフォルダ", "parent_id": "f1", "sibling_order": 1]),
            ("f3", "item", ["title": "新しい形のフォルダ", "is_collection": true]),
            ("c1", "clip", ["title": "古い切り抜き", "url": "https://example.com/1", "note": "古いメモ", "folder_ids": ["f2", "gone"], "status": "archived", "tags": [["id": "t", "name": "見本"]]]),
            ("i1", "item", ["title": "新しい資料", "url": "https://example.com/2", "markdown": "本文", "folder_ids": ["f1"],
                            "attachments": [["id": "b", "filename": "2.png", "content_type": "image/png", "nonce": "n", "position": 2], ["id": "a", "filename": "1.png", "content_type": "image/png", "nonce": "n", "position": 1], ["id": "壊れた"]]]),
            ("n1", "note", ["title": "", "markdown": "題の無いメモ"]),
            ("r1", "item_relation", ["source_item_id": "f3", "target_item_id": "i1", "relation_type": "contains", "position": 5]),
            ("r2", "item_relation", ["source_item_id": "f1", "target_item_id": "i1", "relation_type": "contains", "position": 9, "status": "archived"]),
            ("r3", "item_relation", ["source_item_id": "i1", "target_item_id": "n1", "relation_type": "references"]),
            ("n2", "note", ["title": "資料の中の資料", "folder_ids": ["c1"]]),
            ("r4", "item_relation", ["source_item_id": "i1", "target_item_id": "gone", "relation_type": "references"]),
            ("x1", "classification_rule", ["name": "決まり"]),
            ("z1", "知らない種類", [:]),
        ])
        XCTAssertEqual(l.roots, ["f1", "f3"])
        XCTAssertEqual(l.children["f1"]?.map(\.id), ["f2", "i1"])
        XCTAssertEqual(l.children["f1"]?.map(\.archived), [false, true], "関係の記録が、資料の中の古い書き方より優先")
        XCTAssertEqual(l.children["f2"]?.map(\.archived), [true])
        XCTAssertEqual(l.parents["i1"]?.count, 2)
        XCTAssertEqual(l.references, ["i1": ["n1"]])
        XCTAssertEqual(Set(l.loose.map(\.id)), ["n1", "n2"], "フォルダでないものの中にあっても、どこかに出す")
        XCTAssertEqual(l.tagged("見本").map(\.id), ["c1"])
        XCTAssertEqual([l.entries["c1"]?.markdown, l.entries["i1"]?.markdown, l.entries["n1"]?.title], ["古いメモ", "本文", "名称未設定"])
        XCTAssertEqual(l.entries["i1"]?.pictures.map(\.id), ["a", "b"])
        XCTAssertEqual(l.tags, ["見本": 1])
        XCTAssertEqual(l.unknown, ["z1"])
        XCTAssertEqual(l.search("example 本文").map(\.id), ["i1"])
        XCTAssertEqual(l.search("見本").map(\.id), ["c1"])
        XCTAssertEqual(l.search("  ").count, 0)
    }

    func testFoldersInALoopAreStillReachable() throws {
        let l = try library([("a", "folder", ["name": "A", "parent_id": "b"]), ("b", "folder", ["name": "B", "parent_id": "a"])])
        XCTAssertEqual(l.roots, ["a"])
        XCTAssertEqual(l.children["a"]?.map(\.id), ["b"])
    }

    func testDeletedAndUndecided() throws {
        let l = try library([("a", "item", ["title": "消す"]), ("b", "item", ["title": "決めていない"])]) { s, k, w in
            let c = s.open(k), other = VaultStore.Writer()
            try s.write([.init(id: "a", type: "item", plaintext: nil, replaces: [c.records["a"]!.current.dot])], by: w, after: c, key: k)
            try s.write([.init(id: "b", type: "item", plaintext: Data(#"{"title":"直した"}"#.utf8), replaces: [c.records["b"]!.current.dot])], by: w, at: Date(timeIntervalSinceNow: 10), after: c, key: k)
            try s.write([.init(id: "b", type: "item", plaintext: nil, replaces: [c.records["b"]!.current.dot])], by: other, at: Date(timeIntervalSinceNow: 20), after: c, key: k)
        }
        XCTAssertEqual(Set(l.entries.keys), ["b"])
        XCTAssertEqual(l.entries["b"]?.title, "直した")
        XCTAssertEqual(l.entries["b"]?.hasOtherVersions, true)
    }
}
