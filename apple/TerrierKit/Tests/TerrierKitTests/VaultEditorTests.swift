import XCTest
@testable import TerrierKit

/// 鍵も中身も作り物
final class VaultEditorTests: XCTestCase {
    private var tmp: URL!
    private var root: URL { tmp.appendingPathComponent("library") }
    private let png = Data([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]) + Data("作り物の画像".utf8)

    override func setUpWithError() throws {
        tmp = FileManager.default.temporaryDirectory.appendingPathComponent("vaultedit-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
    }
    override func tearDown() { try? FileManager.default.removeItem(at: tmp) }

    private struct Mac {
        let store: VaultStore, key: VaultKey, edit: VaultEditor
        init(_ dir: URL) throws {
            store = try VaultStore(dir: dir)
            key = try VaultKey(vaultID: "v", master: Data(repeating: 7, count: 32))
            edit = VaultEditor(store: store, key: key, writer: .init())
        }
        var now: VaultStore.Contents { store.open(key) }
        var library: VaultLibrary { VaultLibrary(now) }
        func json(_ id: String) throws -> [String: Any] { try XCTUnwrap(JSONSerialization.jsonObject(with: XCTUnwrap(now.records[id]?.current.plaintext)) as? [String: Any]) }
        func change(_ id: String, _ body: (inout VaultDraft) -> Void) throws { var d = try edit.draft(id, now); body(&d); try edit.save(d, after: now) }
    }

    private func mac(_ records: [(String, String, [String: Any])] = []) throws -> Mac {
        let dir = root.appendingPathComponent("vault/v")
        let env = VaultEnvelope(version: 1, vaultID: "v", kdf: "", salt: "", wrapAlgorithm: "", nonce: "", wrappedMasterKey: "", authVerifier: "")
        try VaultStore.place(JSONEncoder().encode(env), at: dir.appendingPathComponent("key.json"))
        try VaultStore.place(Data(#"{"format":"terrier-vault-import-1","vault_id":"v","records":[],"blobs":[]}"#.utf8), at: dir.appendingPathComponent("import.vault"))
        let m = try Mac(dir)
        try m.store.compact(m.now, key: m.key)
        if !records.isEmpty { try m.store.write(records.map { .init(id: $0.0, type: $0.1, plaintext: try JSONSerialization.data(withJSONObject: $0.2), replaces: []) }, by: .init(), after: m.now, key: m.key) }
        return m
    }

    func testAddEditDelete() throws {
        let m = try mac()
        var f = VaultDraft(folder: true, in: nil); f.title = "旅"
        try m.edit.save(f, after: m.now)
        var d = VaultDraft(folder: false, in: f.id)
        XCTAssertThrowsError(try m.edit.save(d, after: m.now)) { XCTAssertEqual($0 as? VaultEditError, .empty) }
        d.title = "宿"; d.markdown = "[旅](nou://item/\(f.id)) と [無い](nou://item/none)"; d.tags = ["候補"]; d.added = [try .init(filename: "a.png", data: png)]
        try m.edit.save(d, after: m.now)
        var l = m.library, e = try XCTUnwrap(l.entries[d.id])
        XCTAssertEqual(l.roots, [f.id]); XCTAssertEqual(l.parents[d.id], [f.id]); XCTAssertEqual(l.references[d.id], [f.id]); XCTAssertEqual(e.tags, ["候補"])
        let p = try XCTUnwrap(e.pictures.first)
        XCTAssertEqual(try m.key.openAttachment(id: p.id, itemID: d.id, nonce: p.nonce, ciphertext: m.store.blob(p.id)), png)
        XCTAssertTrue(m.now.problems.isEmpty)

        // 同じ名前のタグは同じ ID・外したフォルダとリンクは消える・画像は詰め直しで消える
        var other = VaultDraft(folder: false, in: nil); other.title = "別"; other.tags = ["候補"]
        try m.edit.save(other, after: m.now)
        XCTAssertEqual((try m.json(other.id)["tags"] as? [[String: Any]])?.first?["id"] as? String, (try m.json(d.id)["tags"] as? [[String: Any]])?.first?["id"] as? String)
        XCTAssertThrowsError(try m.edit.delete(XCTUnwrap(m.library.entries[f.id]), after: m.now)) { XCTAssertEqual($0 as? VaultEditError, .notEmpty) }
        try m.change(d.id) { $0.folders = []; $0.markdown = "直した"; $0.pictures = [] }
        l = m.library; e = try XCTUnwrap(l.entries[d.id])
        XCTAssertNil(l.parents[d.id]); XCTAssertNil(l.references[d.id]); XCTAssertEqual(e.markdown, "直した"); XCTAssertFalse(e.hasOtherVersions)
        XCTAssertTrue(m.store.hasBlob(p.id))
        try m.edit.delete(e, after: m.now)
        try m.edit.delete(XCTUnwrap(m.library.entries[f.id]), after: m.now)
        XCTAssertEqual(Array(m.library.entries.keys), [other.id])
        try m.store.compact(m.now, key: m.key)
        XCTAssertFalse(m.store.hasBlob(p.id)); XCTAssertEqual(Array(m.library.entries.keys), [other.id]); XCTAssertTrue(m.now.problems.isEmpty)
    }

    /// 古い形の記録を直しても、置き場所・知らない項目を失わない
    func testOldShapesKeepWhatTheyHad() throws {
        let m = try mac([
            ("f1", "folder", ["name": "上", "sibling_order": 3, "知らない": "残す"]), ("f2", "folder", ["name": "中", "parent_id": "f1"]), ("f3", "folder", ["name": "ほか"]),
            ("c1", "clip", ["title": "切り抜き", "url": "https://example.com/1", "note": "メモ", "folder_ids": ["f2", "まだ無い"], "placement_states": ["f2": ["status": "archived"]], "youtube_video_id": "x",
                            "attachments": [["id": "形が違う"]]]),
        ])
        try m.change("c1") { XCTAssertEqual($0.markdown, "メモ"); $0.title = "直した"; $0.folders.append("f3") }
        let j = try m.json("c1"), l = m.library
        XCTAssertEqual(m.now.records["c1"]?.current.type, "item")
        XCTAssertEqual(j["youtube_video_id"] as? String, "x"); XCTAssertEqual(j["markdown"] as? String, "メモ"); XCTAssertNil(j["note"])
        XCTAssertEqual(j["folder_ids"] as? [String], ["まだ無い"]); XCTAssertEqual((j["attachments"] as? [Any])?.count, 1)
        XCTAssertEqual(Set(l.parents["c1"] ?? []), ["f2", "f3"]); XCTAssertEqual(l.children["f2"]?.map(\.archived), [true])
        try m.change("f2") { $0.title = "中を直した" }
        XCTAssertEqual(m.library.parents["f2"], ["f1"])
        try m.change("f1") { $0.title = "上を直した" }
        XCTAssertEqual(try m.json("f1")["知らない"] as? String, "残す"); XCTAssertEqual(try m.json("f1")["collection_order"] as? Int, 3)
        XCTAssertEqual(m.library.roots, ["f1", "f3"], "持っていた順番を失わない")
        XCTAssertThrowsError(try m.change("f1") { $0.folders = ["f2"] }) { XCTAssertEqual($0 as? VaultEditError, .cycle) }
        // 外したら、古い書き方からも戻ってこない
        try m.change("c1") { $0.folders = [] }
        XCTAssertNil(m.library.parents["c1"])
    }

    /// 印の無い親にも、フォルダと同じ決まりを当てる
    func testUnmarkedParentsAreGuarded() throws {
        let m = try mac([("p", "item", ["title": "印の無い親"]), ("c", "item", ["title": "中", "is_collection": true, "folder_ids": ["p"]])])
        XCTAssertThrowsError(try m.change("p") { $0.folders = ["c"] }) { XCTAssertEqual($0 as? VaultEditError, .cycle) }
        XCTAssertThrowsError(try m.edit.delete(XCTUnwrap(m.library.entries["p"]), after: m.now)) { XCTAssertEqual($0 as? VaultEditError, .notEmpty) }
        try m.change("p") { $0.title = "直した" }
        XCTAssertEqual(try m.json("p")["is_collection"] as? Bool, nil, "印は、勝手に付けない"); XCTAssertEqual(m.library.folders, ["p": ["c"]])
    }

    /// アーカイブしたフォルダの題を直しても、アーカイブのままで、入れ子も動かない。外せば、戻ってこない
    func testAnArchivedFolderStaysArchived() throws {
        let m = try mac([("a", "folder", ["name": "上"]), ("b", "folder", ["name": "下", "parent_id": "a", "status": "archived"])])
        for _ in 0..<2 {
            try m.change("b") { $0.title += "・直した" }
            XCTAssertEqual(m.library.folders, ["a": ["b"]]); XCTAssertEqual(m.library.children["a"]?.map(\.archived), [true])
        }
        try m.change("b") { $0.folders = [] }
        XCTAssertEqual(m.library.folders, [:]); XCTAssertNil(m.library.parents["b"])
    }

    /// 前からある輪は、ほかの所を直すのを妨げない
    func testALoopCanStillBeEdited() throws {
        let m = try mac([("a", "folder", ["name": "A", "parent_id": "b"]), ("b", "folder", ["name": "B", "parent_id": "a"])])
        try m.change("a") { $0.title = "直した" }
        XCTAssertEqual(m.library.entries["a"]?.title, "直した"); XCTAssertEqual(m.library.parents, ["a": ["b"], "b": ["a"]])
        try m.change("a") { $0.folders = [] }
        XCTAssertEqual(m.library.folders, ["a": ["b"]])
    }

    /// 新旧の形をでたらめに混ぜた保管庫で、何も変えずに保存しても、取り込みを確定しても、入れ子は変わらない
    func testSavingDoesNotMoveFolders() throws {
        var seed: UInt64 = 20
        func roll(_ n: Int) -> Int { seed = seed &* 6364136223846793005 &+ 1442695040888963407; return Int((seed >> 33) % UInt64(n)) }
        for round in 0..<40 {
            var records: [(String, String, [String: Any])] = []
            for i in 0..<8 {
                let type = ["item", "item", "folder", "folder", "clip", "note"][roll(6)]
                var j: [String: Any] = [type == "folder" ? "name" : "title": "作り物 \(i)"]
                if roll(2) == 0 { j["is_collection"] = roll(2) == 0 }
                if roll(3) == 0 { j["sibling_order"] = roll(4) }
                if roll(3) == 0 { j["collection_order"] = roll(4) }
                if roll(3) == 0 { j["status"] = "archived" }
                // 親は、いつも前のもの(輪にしない)か、見当たらないもの
                func parent() -> String { i == 0 || roll(8) == 0 ? "無い" : "i\(roll(i))" }
                if roll(2) == 0 { if type == "folder" { j["parent_id"] = parent() } else { j["folder_ids"] = (0..<roll(3)).map { _ in parent() } } }
                records.append(("i\(i)", type, j))
                for k in 0..<2 where roll(3) == 0 {
                    records.append(("r\(i)-\(k)", "item_relation", ["owner_item_id": "i\(i)", "source_item_id": parent(), "target_item_id": "i\(i)", "relation_type": "contains",
                                                                    "position": roll(2) == 0 ? NSNull() : roll(4) as Any, "status": roll(3) == 0 ? "archived" : "inbox"]))
                }
            }
            let m = try mac(records), before = m.library
            for i in 0..<8 where roll(2) == 0 {
                try m.change("i\(i)") { _ in }
                let after = m.library
                XCTAssertEqual(after.folderParents.mapValues(Set.init), before.folderParents.mapValues(Set.init), "\(round) 回目 i\(i)"); XCTAssertEqual(after.children.mapValues(Set.init), before.children.mapValues(Set.init), "\(round) 回目 i\(i)")
                XCTAssertEqual(Set(after.roots), Set(before.roots), "\(round) 回目 i\(i)")
            }
            let edited = m.library
            try m.store.compact(m.now, key: m.key)
            XCTAssertEqual(m.library.folders, edited.folders); XCTAssertEqual(m.library.roots, edited.roots)
            try FileManager.default.removeItem(at: m.store.dir)
        }
    }

    func testTwoMacsThenChoose() throws {
        let a = try mac([("i", "item", ["title": "元"])]), b = try Mac(a.store.dir)
        var x = try a.edit.draft("i", a.now), y = try b.edit.draft("i", b.now)
        x.title = "A の直し"; y.title = "B の直し"
        XCTAssertFalse(try a.edit.save(x, after: a.now))
        XCTAssertTrue(try b.edit.save(y, after: b.now), "2 つになったと知らせる")
        let e = try XCTUnwrap(a.library.entries["i"]), c = try XCTUnwrap(a.library.choices["i"])
        XCTAssertEqual(Set(c.map { $0.entry?.title }), ["A の直し", "B の直し"])
        XCTAssertThrowsError(try a.edit.draft("i", a.now), "先に選ぶ")
        try a.edit.choose(XCTUnwrap(c.first { $0.entry?.title == "A の直し" }), of: e, after: a.now)
        XCTAssertEqual(a.library.entries["i"]?.title, "A の直し"); XCTAssertTrue(a.library.choices.isEmpty)
        XCTAssertThrowsError(try b.edit.delete(e, after: b.now), "画面が古いままなら、消さない") { XCTAssertEqual($0 as? VaultEditError, .changed) }

        // 片方が消し、片方が直した
        let z = try b.edit.draft("i", b.now)
        try a.edit.delete(XCTUnwrap(a.library.entries["i"]), after: a.now)
        XCTAssertTrue(try b.edit.save(z, after: b.now))
        let gone = try XCTUnwrap(b.library.choices["i"]?.first { $0.entry == nil })
        try b.edit.choose(gone, of: XCTUnwrap(b.library.entries["i"]), after: b.now)
        XCTAssertNil(b.library.entries["i"])
    }

    /// 書いているあいだに、別の Mac が足したフォルダ・外したフォルダを、戻さない
    func testFoldersChangedMeanwhile() throws {
        let m = try mac([("f1", "item", ["title": "1", "is_collection": true]), ("f2", "item", ["title": "2", "is_collection": true]), ("f3", "item", ["title": "3", "is_collection": true])])
        var d = VaultDraft(folder: false, in: "f1"); d.title = "資料"
        try m.edit.save(d, after: m.now)
        var mine = try m.edit.draft(d.id, m.now)
        try m.change(d.id) { $0.folders = ["f2"] }
        mine.folders.append("f3")
        try m.edit.save(mine, after: m.now)
        XCTAssertEqual(Set(m.library.parents[d.id] ?? []), ["f2", "f3"])
    }

    func testTakeOut() throws {
        let m = try mac()
        var d = VaultDraft(folder: false, in: nil)
        d.title = "外へ: \"出す\"/資料"; d.url = "https://Example.com/a"; d.markdown = "本文"; d.tags = ["a, b", "見本"]
        d.added = [try .init(filename: "../x.png", data: png), try .init(filename: "X.PNG", data: png)]
        try m.edit.save(d, after: m.now)
        let e = try XCTUnwrap(m.library.entries[d.id]), blob = m.store.dir.appendingPathComponent("blobs/\(e.pictures[1].id)"), away = tmp.appendingPathComponent("away")
        // 画像が開けなければ、何も書かない
        try FileManager.default.moveItem(at: blob, to: away)
        XCTAssertThrowsError(try m.edit.takeOut(e, root: root, after: m.now)) { XCTAssertEqual($0 as? VaultEditError, .pictureMissing) }
        XCTAssertFalse(FileManager.default.fileExists(atPath: root.appendingPathComponent("items").path))
        try FileManager.default.moveItem(at: away, to: blob)
        XCTAssertThrowsError(try m.edit.takeOut(e, root: root, after: m.now, stillOpen: { false }), "閉じたあとは、平文を書かない")
        XCTAssertFalse(FileManager.default.fileExists(atPath: root.appendingPathComponent("items").path)); XCTAssertNotNil(m.library.entries[d.id])
        let out = try m.edit.takeOut(e, root: root, after: m.now)
        XCTAssertTrue(out.removed); XCTAssertNil(m.library.entries[d.id])
        let u = root.appendingPathComponent(out.path), text = try String(contentsOf: u, encoding: .utf8), f = try XCTUnwrap(MarkdownFile(parsing: text))
        XCTAssertEqual([f.scalar("title"), f.scalar("type"), f.scalar("site"), f.nested("capture", "state")], [e.title, "clip", "example.com", "skipped"])
        XCTAssertEqual(f.list("tags"), ["a, b", "見本"]); XCTAssertTrue(f.body.hasPrefix("## メモ\n\n本文\n"))
        let pics = try FileManager.default.contentsOfDirectory(atPath: u.deletingPathExtension().path)
        XCTAssertEqual(pics.count, 2)
        for p in pics { XCTAssertEqual(try Data(contentsOf: u.deletingPathExtension().appendingPathComponent(p)), png); XCTAssertTrue(f.body.contains("/\(p)>)")) }
        XCTAssertFalse(text.contains(d.id))
        if let keep = ProcessInfo.processInfo.environment["TERRIER_KEEP_TAKEOUT"] { try FileManager.default.copyItem(at: root, to: URL(fileURLWithPath: keep)) }
    }

    /// 消した版と直した版から直したほうを選ぶと、元のフォルダ・リンクに戻る。知らない種類の関係も失わない
    func testChoosingBringsBackThePlaceAndLinks() throws {
        let a = try mac([("f", "item", ["title": "フォルダ", "is_collection": true]), ("t", "item", ["title": "先"]), ("i", "item", ["title": "元", "markdown": "nou://item/t"]),
                         ("r1", "item_relation", ["source_item_id": "f", "target_item_id": "i", "relation_type": "contains"]),
                         ("r2", "item_relation", ["source_item_id": "i", "target_item_id": "t", "relation_type": "references"]),
                         ("r3", "item_relation", ["source_item_id": "t", "target_item_id": "i", "relation_type": "まだ知らない関係"])]), b = try Mac(a.store.dir)
        var mine = try b.edit.draft("i", b.now); mine.title = "直した"
        try a.edit.delete(XCTUnwrap(a.library.entries["i"]), after: a.now)
        XCTAssertNil(a.library.children["f"])
        try b.edit.save(mine, after: b.now)
        try a.edit.choose(XCTUnwrap(a.library.choices["i"]?.first { $0.entry != nil }), of: XCTUnwrap(a.library.entries["i"]), after: a.now)
        XCTAssertEqual(a.library.parents["i"], ["f"]); XCTAssertEqual(a.library.references["i"], ["t"]); XCTAssertNotNil(a.now.records["r3"]?.current.plaintext)

        // 片方がリンクを足し、もう片方が古い本文で保存した。足したほうを選ぶ
        var x = try a.edit.draft("i", a.now), y = try b.edit.draft("i", b.now)
        x.markdown += " nou://item/f"; y.title = "題だけ"
        try a.edit.save(x, after: a.now); try b.edit.save(y, after: b.now)
        try a.edit.choose(XCTUnwrap(a.library.choices["i"]?.first { $0.entry?.title == "直した" }), of: XCTUnwrap(a.library.entries["i"]), after: a.now)
        XCTAssertEqual(Set(a.library.references["i"] ?? []), ["t", "f"])
    }

    /// 書いているあいだに、別の Mac が画像を外して捨てた
    func testAPictureThrownAwayMeanwhile() throws {
        let m = try mac()
        var d = VaultDraft(folder: false, in: nil); d.title = "資料"; d.added = [try .init(filename: "a.png", data: png)]
        try m.edit.save(d, after: m.now)
        var mine = try m.edit.draft(d.id, m.now); mine.title = "直した"
        try m.change(d.id) { $0.pictures = [] }
        try m.store.compact(m.now, key: m.key)
        XCTAssertThrowsError(try m.edit.save(mine, after: m.now)) { XCTAssertEqual($0 as? VaultEditError, .pictureGone("a.png")) }
        mine.pictures = []
        XCTAssertTrue(try m.edit.save(mine, after: m.now))
    }

    /// 前から見当たらない画像があっても、題は直せる。形の分からない添付があるものは、外に出さない(黙って落とさない)
    func testOddAttachments() throws {
        let m = try mac([("i", "item", ["title": "元", "attachments": [["id": "nowhere", "filename": "a.png", "content_type": "image/png", "nonce": "n"]]]),
                         ("k", "item", ["title": "形が違う", "attachments": [["id": "x"]]])])
        try m.change("i") { $0.title = "直した" }
        XCTAssertEqual(m.library.entries["i"]?.pictures.count, 1)
        XCTAssertThrowsError(try m.edit.takeOut(XCTUnwrap(m.library.entries["k"]), root: root, after: m.now)) { XCTAssertEqual($0 as? VaultEditError, .pictureMissing) }
        XCTAssertNotNil(m.library.entries["k"])
    }

    func testTakeOutKeepsTitlesOnOneLine() throws {
        let m = try mac([("i", "item", ["title": "見出し\u{2028}続き\nもっと", "tags": [["id": "t", "name": "a\u{2029}b"]]])])
        let out = try m.edit.takeOut(XCTUnwrap(m.library.entries["i"]), root: root, after: m.now)
        let text = try String(contentsOf: root.appendingPathComponent(out.path), encoding: .utf8)
        XCTAssertEqual(MarkdownFile(parsing: text)?.scalar("title"), "見出し 続き もっと")
        XCTAssertFalse(text.unicodeScalars.contains { $0 == "\u{2028}" || $0 == "\u{2029}" })
    }

    /// 人が書いた見出しを、CLI が書き直す場所と取り違えさせない
    func testTakeOutDemotesHeadings() throws {
        let m = try mac()
        var d = VaultDraft(folder: false, in: nil)
        d.url = "https://example.com/a"; d.markdown = "## 本文\n人が書いた\n### 小見出し\n#タグ\n```\n# コード"; d.added = [try .init(filename: "a.png", data: png)]
        try m.edit.save(d, after: m.now)
        let out = try m.edit.takeOut(XCTUnwrap(m.library.entries[d.id]), root: root, after: m.now)
        let f = try XCTUnwrap(MarkdownFile(parsing: String(contentsOf: root.appendingPathComponent(out.path), encoding: .utf8)))
        XCTAssertTrue(f.body.hasPrefix("## メモ\n\n#### 本文\n人が書いた\n### 小見出し\n#タグ\n```\n# コード\n```\n\n![]("), f.body)
    }

    func testPicturesAreCheckedByContent() throws {
        XCTAssertThrowsError(try VaultDraft.NewPicture(filename: "a.png", data: Data("<html>".utf8)))
        XCTAssertThrowsError(try VaultDraft.NewPicture(filename: "a.png", data: png + Data(count: 10 << 20)))
        XCTAssertEqual(try VaultDraft.NewPicture(filename: "a.txt", data: png).contentType, "image/png")
    }

    func testSealedDraft() throws {
        let m = try mac([("i", "item", ["title": "元"])])
        var d = try m.edit.draft("i", m.now); d.title = "書きかけ"; d.added = [try .init(filename: "a.png", data: png)]
        let s = try d.sealed(m.key)
        XCTAssertNil(s.range(of: Data("書きかけ".utf8))); XCTAssertEqual(try VaultDraft(sealed: s, key: m.key), d)
        XCTAssertThrowsError(try VaultDraft(sealed: s, key: VaultKey(vaultID: "v", master: Data(repeating: 8, count: 32))))
    }
}
