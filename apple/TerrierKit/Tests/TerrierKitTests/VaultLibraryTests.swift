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
        XCTAssertEqual(l.loose.map(\.id), ["n1"])
        XCTAssertEqual(l.folders["f2"], ["c1"], "印の無い資料も、中に何かあればフォルダ"); XCTAssertEqual(l.children["c1"]?.map(\.id), ["n2"])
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

    // MARK: 入れ子の形(どれをフォルダと見るか・どこに入れるか・並び)

    private func contains(_ id: String, _ from: String, _ to: String, _ more: [String: Any] = [:]) -> (String, String, [String: Any]) {
        (id, "item_relation", ["source_item_id": from, "target_item_id": to, "relation_type": "contains"].merging(more) { $1 })
    }
    private func folder(_ id: String, _ title: String, _ more: [String: Any] = [:]) -> (String, String, [String: Any]) {
        (id, "item", ["title": title, "is_collection": true].merging(more) { $1 })
    }

    /// 印の無い資料が親でも、その下のフォルダはその中に出る。親は、開けて、資料としても読める
    func testAnUnmarkedParentIsAFolder() throws {
        let l = try library([folder("a", "上"), ("p", "item", ["title": "印の無い親", "markdown": "本文"]), folder("c", "下"), contains("r1", "a", "p"), contains("r2", "p", "c"),
                             ("q", "note", ["title": "上に置いた親"]), ("n", "note", ["title": "中のメモ"]), contains("r3", "q", "n", ["status": "archived"])])
        XCTAssertEqual(l.roots, ["a", "q"]); XCTAssertEqual(l.folders, ["a": ["p"], "p": ["c"]])
        XCTAssertEqual(l.entries["p"]?.isFolder, true); XCTAssertEqual(l.entries["p"]?.isCollection, false); XCTAssertEqual(l.entries["p"]?.markdown, "本文")
        XCTAssertEqual(l.children["a"]?.map(\.id), ["p"]); XCTAssertEqual(l.loose.map(\.id), ["q"], "どこにも入っていない親は、資料としても出す")
    }

    /// 古い形のフォルダは、印が「違う」になっていてもフォルダ
    func testAnOldFolderIsAlwaysAFolder() throws {
        let l = try library([("a", "folder", ["name": "上"]), ("b", "folder", ["name": "中", "parent_id": "a", "is_collection": false]), ("c", "folder", ["name": "下", "parent_id": "b"])])
        XCTAssertEqual(l.roots, ["a"]); XCTAssertEqual(l.folders, ["a": ["b"], "b": ["c"]])
    }

    /// アーカイブした置き場所は、木には使わない(中の一覧には出す)。ほかに置き場所が無ければ、いちばん上に出る
    func testArchivedPlacementsAreNotInTheTree() throws {
        let l = try library([folder("a", "あ"), folder("b", "い"), folder("c", "う"), folder("d", "え"),
                             contains("r1", "a", "c", ["status": "archived"]), contains("r2", "b", "c"), contains("r3", "a", "d", ["status": "archived"])])
        XCTAssertEqual(l.roots, ["a", "b", "d"]); XCTAssertEqual(l.folders, ["b": ["c"]])
        XCTAssertEqual(l.children["a"]?.map(\.id), ["c", "d"]); XCTAssertEqual(l.children["a"]?.map(\.archived), [true, true])
    }

    /// 古い書き方だけのときは、アーカイブしてあっても、初めの親の下に出る
    func testOldArchivedFoldersStayUnderTheirParent() throws {
        let l = try library([folder("a", "あ"), folder("b", "い"), folder("c", "う", ["folder_ids": ["b", "a"], "status": "archived"]), ("d", "folder", ["name": "え", "parent_id": "a", "status": "archived"])])
        XCTAssertEqual(l.roots, ["a", "b"]); XCTAssertEqual(l.folders, ["a": ["d"], "b": ["c"]])
    }

    /// 置き場所ごとの印の欄があれば、空でも、資料ぜんたいの印は見ない
    func testAPlacementsOwnStateWins() throws {
        let l = try library([folder("a", "あ"), folder("b", "い"), ("c", "clip", ["title": "う", "url": "https://example.com", "folder_ids": ["a", "b"], "status": "archived", "placement_states": ["a": ["status": NSNull()], "b": ["version": 2]] as [String: Any]])])
        XCTAssertEqual(l.children["a"]?.map(\.archived), [false]); XCTAssertEqual(l.children["b"]?.map(\.archived), [true])
    }

    /// 並び:関係の順番 → 資料が持つ順番 → 名前(日本語の決まり。数は 1 文字ずつ見る)
    func testOrder() throws {
        let l = try library([folder("a", "ん", ["collection_order": 1]), ("b", "folder", ["name": "を", "sibling_order": 0, "collection_order": 9]), folder("c", "2 の章"), folder("d", "10 の章"),
                             folder("e", "1", ["collection_order": 5]), folder("f", "2", ["collection_order": 3]), folder("g", "3", ["collection_order": 0]),
                             contains("r1", "a", "e", ["position": 1]), contains("r2", "a", "f"), contains("r3", "a", "g", ["position": 2]),
                             ("m", "note", ["title": "題のあるメモ"]), ("n", "note", ["markdown": "題の無いメモ"]), contains("r4", "c", "m"), contains("r5", "c", "n")])
        XCTAssertEqual(l.roots, ["b", "a", "d", "c"]); XCTAssertEqual(l.folders["a"], ["e", "g", "f"]); XCTAssertEqual(l.children["a"]?.map(\.id), ["e", "g", "f"])
        XCTAssertEqual(l.children["c"]?.map(\.id), ["n", "m"], "題の無い資料は先")
    }

    /// 同じ組の関係が 2 つあるときは、どちらかがアーカイブしていなければ、木に出す
    func testDuplicateRelations() throws {
        let l = try library([folder("a", "上"), folder("b", "下"), contains("r1", "a", "b", ["status": "archived"]), contains("r2", "a", "b")])
        XCTAssertEqual(l.roots, ["a"]); XCTAssertEqual(l.folders, ["a": ["b"]]); XCTAssertEqual(l.children["a"]?.count, 1)
    }

    /// 親が見当たらないフォルダも、消えずに、いちばん上のうしろに出る。中身を消したあとの資料は、フォルダのままにしない
    func testMissingParentsAndChildren() throws {
        let l = try library([folder("a", "あ"), folder("z", "ん"), contains("r1", "無い", "a"), ("p", "note", ["title": "もとの親"]), contains("r2", "p", "消した")])
        XCTAssertEqual(l.roots, ["z", "a"]); XCTAssertEqual(l.entries["p"]?.isFolder, false)
    }
}
