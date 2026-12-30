import CryptoKit
import XCTest
@testable import TerrierKit

/// 鍵も中身も作り物。見本(vault-vectors.json)は、nou の実装に作り物の鍵を渡して作った
final class VaultTests: XCTestCase {
    private let mac1 = VaultStore.Writer(), mac2 = VaultStore.Writer()

    private struct Vectors: Decodable {
        struct Rec: Decodable { let id, record_type, nonce, ciphertext, plaintext: String }
        struct Att: Decodable { let id, item_id, owner_token, nonce, ciphertext, plaintext: String }
        struct Rel: Decodable { let owner, source, target, type, id: String }
        let recovery_code, master_key: String
        let envelope: VaultEnvelope
        let record: Rec
        let attachment: Att
        let relation: Rel
    }

    private func vectors() throws -> Vectors {
        try JSONDecoder().decode(Vectors.self, from: Data(contentsOf: XCTUnwrap(Bundle.module.url(forResource: "vault-vectors", withExtension: "json"))))
    }

    private func key() throws -> VaultKey {
        let v = try vectors()
        return try VaultKey(envelope: v.envelope, recovery: VaultRecoveryCode(v.recovery_code))
    }

    // MARK: 暗号

    func testNouVectors() throws {
        let v = try vectors(), k = try key()
        XCTAssertEqual(k.withMaster { Data($0) }, Data(base64URL: v.master_key))
        let r = v.record
        XCTAssertEqual(try k.openRecord(id: r.id, type: r.record_type, nonce: r.nonce, ciphertext: r.ciphertext), Data(r.plaintext.utf8))
        let again = try k.sealRecord(id: r.id, type: r.record_type, plaintext: Data(r.plaintext.utf8), nonce: AES.GCM.Nonce(data: XCTUnwrap(Data(base64URL: r.nonce))))
        XCTAssertEqual(again.ciphertext, r.ciphertext, "同じ nonce なら、nou と同じ暗号文になる")
        let a = v.attachment
        XCTAssertEqual(k.ownerToken(itemID: a.item_id), a.owner_token)
        XCTAssertEqual(try k.openAttachment(id: a.id, itemID: a.item_id, nonce: a.nonce, ciphertext: XCTUnwrap(Data(base64URL: a.ciphertext))), Data(base64URL: a.plaintext))
        let e = v.relation
        XCTAssertEqual(k.relationID(owner: e.owner, source: e.source, target: e.target, type: e.type), e.id)
    }

    func testCiphertextIsBoundToItsPlace() throws {
        let r = try vectors().record, a = try vectors().attachment, k = try key()
        XCTAssertThrowsError(try k.openRecord(id: "other", type: r.record_type, nonce: r.nonce, ciphertext: r.ciphertext))
        XCTAssertThrowsError(try k.openRecord(id: r.id, type: "folder", nonce: r.nonce, ciphertext: r.ciphertext))
        XCTAssertThrowsError(try k.openAttachment(id: a.id, itemID: "other", nonce: a.nonce, ciphertext: XCTUnwrap(Data(base64URL: a.ciphertext))))
        let f = try k.sealFile(Data("x".utf8), name: "changes/a.vault")
        XCTAssertEqual(try k.openFile(f, name: "changes/a.vault"), Data("x".utf8))
        XCTAssertThrowsError(try k.openFile(f, name: "changes/b.vault"))
    }

    func testRecoveryCode() throws {
        let v = try vectors()
        XCTAssertNoThrow(try VaultRecoveryCode("  \(v.recovery_code)\n"))
        for bad in ["", "nou-v1.x", "nou-v2.vault-sample.AAAA", "nou-v1.vault-sample.AAAA", "nou-v1..\(v.master_key)", v.recovery_code + "="] {
            XCTAssertThrowsError(try VaultRecoveryCode(bad), bad) { XCTAssertEqual($0 as? VaultError, .badRecoveryCode) }
        }
        for wrong in ["nou-v1.vault-sample.\(v.master_key)", v.recovery_code.replacingOccurrences(of: "vault-sample", with: "another")] {
            XCTAssertThrowsError(try VaultKey(envelope: v.envelope, recovery: VaultRecoveryCode(wrong))) { XCTAssertEqual($0 as? VaultError, .wrongRecoveryKey) }
        }
    }

    func testKeysDoNotPrintThemselves() throws {
        let c = try VaultRecoveryCode(vectors().recovery_code), k = try key()
        var out = ""
        dump(c, to: &out); dump(k, to: &out)
        out += "\(c) \(k) \(String(reflecting: c)) \(String(reflecting: k))"
        XCTAssertFalse(out.contains("SymmetricKey"), out)
    }

    // MARK: 置き場

    /// 記録 2 つ・消した印 1 つ・画像 1 枚を、写した形で置く
    private func makeStore() throws -> VaultStore {
        let v = try vectors(), k = try key()
        let root = FileManager.default.temporaryDirectory.appendingPathComponent("vault-\(UUID().uuidString)")
        addTeardownBlock { try? FileManager.default.removeItem(at: root) }
        let dir = root.appendingPathComponent("vault/vault-sample")
        try VaultStore.place(JSONEncoder().encode(v.envelope), at: dir.appendingPathComponent("key.json"))
        let rows = try [("a", "item", "作り物 A|img-1", 0), ("b", "folder", "作り物 B", 0), ("gone", "item", "消したもの", 1)].map { id, type, text, dead -> [String: Any] in
            let s = try k.sealRecord(id: id, type: type, plaintext: Data(text.utf8))
            return ["id": id, "record_type": type, "nonce": s.nonce, "ciphertext": s.ciphertext, "crypto_version": 1, "schema_version": 1, "tombstone": dead, "updated_at": "2026-01-01T00:00:00Z", "version": 1]
        }
        let image = try k.sealAttachment(id: "img-1", itemID: "a", plaintext: Data("画像".utf8)).ciphertext
        try VaultStore.place(image, at: dir.appendingPathComponent("blobs/img-1"))
        let body: [String: Any] = ["format": "terrier-vault-import-1", "vault_id": "vault-sample", "records": rows, "blobs": [["id": "img-1", "byte_size": image.count, "owner_token": k.ownerToken(itemID: "a")]]]
        try VaultStore.place(JSONSerialization.data(withJSONObject: body), at: dir.appendingPathComponent("import.vault"))
        guard case .ready(let s)? = try VaultStore.all(root: root).first else { throw VaultError.damaged("見本") }
        return s
    }

    private func text(_ c: VaultStore.Contents, _ id: String) -> String? { c.records[id]?.current.plaintext.map(shown) }
    private func shown(_ d: Data) -> String { String(String(decoding: d, as: UTF8.self).prefix { $0 != "|" }) }

    private func edit(_ s: VaultStore, _ c: VaultStore.Contents, _ id: String, _ text: String?, on writer: VaultStore.Writer, at: TimeInterval = 0, pictured: Bool = true, key other: VaultKey? = nil) throws {
        try s.write([.init(id: id, type: "item", plaintext: text.map { Data(($0 + (id == "a" && pictured ? "|img-1" : "")).utf8) }, replaces: c.records[id].map(\.heads) ?? [])],
                    by: writer, at: Date(timeIntervalSince1970: 1_800_000_000 + at), after: c, key: other ?? key())
    }

    private func files(_ s: VaultStore, _ sub: String) throws -> [URL] {
        try FileManager.default.contentsOfDirectory(at: s.dir.appendingPathComponent(sub), includingPropertiesForKeys: nil)
    }

    func testReadAddEditDelete() throws {
        let s = try makeStore(), k = try key()
        var c = s.open(k)
        XCTAssertEqual(c.problems, .init())
        XCTAssertEqual([text(c, "a"), text(c, "b"), text(c, "gone")], ["作り物 A", "作り物 B", nil])
        try edit(s, c, "a", "直した", on: mac1); c = s.open(k)
        try edit(s, c, "new", "足した", on: mac1); c = s.open(k)
        try edit(s, c, "new", nil, on: mac1); c = s.open(k)
        XCTAssertEqual([text(c, "a"), text(c, "new")], ["直した", nil])
        XCTAssertNotNil(c.records["new"])
        XCTAssertEqual(c.clock, ["import": 1, mac1.id: 3])
        XCTAssertTrue(c.problems.isEmpty)
    }

    func testTwoMacsEditingTheSameRecordKeepsBoth() throws {
        let s = try makeStore(), k = try key(), before = s.open(k)
        try edit(s, before, "a", "Mac 1 の版", on: mac1, at: 0)
        try edit(s, before, "a", "Mac 2 の版", on: mac2, at: 10)
        var c = s.open(k)
        let r = try XCTUnwrap(c.records["a"])
        XCTAssertEqual(text(c, "a"), "Mac 2 の版")
        XCTAssertEqual(r.others.map { shown($0.plaintext!) }, ["Mac 1 の版"])
        try s.write([.init(id: "a", type: "item", plaintext: Data("選んだ版".utf8), replaces: [r.current.dot] + r.others.map(\.dot))], by: mac1, after: c, key: k)
        c = s.open(k)
        XCTAssertEqual(text(c, "a"), "選んだ版")
        XCTAssertEqual(c.records["a"]?.others.count, 0)
    }

    func testNoticesWhatHasNotArrived() throws {
        let s = try makeStore(), k = try key()
        try edit(s, s.open(k), "a", "1", on: mac1)
        let first = try XCTUnwrap(files(s, "changes").first)
        try edit(s, s.open(k), "b", "2", on: mac2)
        let all = s.open(k)
        let keep = try Data(contentsOf: first)

        // mac2 の変更だけが届いた:mac1 の変更があることを、mac2 の番号から知る
        try FileManager.default.removeItem(at: first)
        var c = s.open(k)
        XCTAssertEqual(c.problems.missing, [.init(writer: mac1.id, n: 1)])
        XCTAssertTrue(c.problems.mayBeStale)
        XCTAssertThrowsError(try s.compact(c, key: k)) { XCTAssertEqual($0 as? VaultError, .incomplete) }

        // 身代わりのファイルだけがある
        let stand = first.deletingLastPathComponent().appendingPathComponent(".\(first.lastPathComponent).icloud")
        try Data().write(to: stand)
        c = s.open(k)
        XCTAssertEqual(c.problems.waiting, ["changes/\(first.lastPathComponent)"])
        try FileManager.default.removeItem(at: stand)

        // どちらも届いていなくても、前に見た番号から分かる
        for f in try files(s, "changes") { try FileManager.default.removeItem(at: f) }
        XCTAssertTrue(s.open(k).problems.isEmpty)
        XCTAssertEqual(s.open(k, remembered: all.clock).problems.missing.count, 2)

        try keep.write(to: first)
        try FileManager.default.removeItem(at: s.dir.appendingPathComponent("import.vault"))
        XCTAssertTrue(s.open(k).problems.missing.contains(.init(writer: "import", n: 1)))
    }

    func testCountsWhatCannotBeRead() throws {
        let s = try makeStore(), k = try key()
        try edit(s, s.open(k), "b", "x", on: mac1)
        let change = try XCTUnwrap(files(s, "changes").first)
        var d = try Data(contentsOf: change); d[d.count - 1] ^= 1; try d.write(to: change)
        let imp = s.dir.appendingPathComponent("import.vault")
        var j = try XCTUnwrap(JSONSerialization.jsonObject(with: Data(contentsOf: imp)) as? [String: Any])
        var rows = try XCTUnwrap(j["records"] as? [[String: Any]]); rows[0]["record_type"] = "folder"; j["records"] = rows
        try JSONSerialization.data(withJSONObject: j).write(to: imp)
        try Data("短い".utf8).write(to: s.dir.appendingPathComponent("blobs/img-1"))
        let c = s.open(k)
        XCTAssertEqual(c.problems.damagedFiles, ["changes/\(change.lastPathComponent)"])
        XCTAssertEqual(c.problems.damagedRecords, ["a"])
        XCTAssertEqual(c.problems.missingBlobs, ["img-1"])
        XCTAssertEqual(text(c, "b"), "作り物 B", "読めるものは出す")
    }

    func testCompactingReallyRemovesOldVersions() throws {
        let s = try makeStore(), k = try key()
        let old = try Data(contentsOf: s.dir.appendingPathComponent("import.vault"))
        let before = s.open(k)
        try edit(s, before, "a", "直した", on: mac1)
        try edit(s, s.open(k), "b", nil, on: mac1)
        let deletion = try files(s, "changes").map { ($0, try Data(contentsOf: $0)) }
        try s.compact(s.open(k), key: k)
        XCTAssertEqual(try files(s, "changes").count, 0)
        XCTAssertFalse(FileManager.default.fileExists(atPath: s.dir.appendingPathComponent("import.vault").path))
        var c = s.open(k)
        XCTAssertTrue(c.problems.isEmpty)
        XCTAssertEqual(c.records.compactMapValues { $0.current.plaintext.map(shown) }, ["a": "直した"])

        // 詰め直す前のファイルが iCloud から戻ってきても、生き返らない
        try old.write(to: s.dir.appendingPathComponent("import.vault"))
        for (u, d) in deletion { try d.write(to: u) }
        c = s.open(k)
        XCTAssertEqual(Set(c.records.filter { $0.value.current.plaintext != nil }.keys), ["a"])
        XCTAssertEqual(text(c, "a"), "直した")

        // 詰め直しを知らない Mac が、前の版を直していた:その変更は残る
        try edit(s, before, "a", "別の Mac の直し", on: mac2, at: 5)
        c = s.open(k)
        XCTAssertEqual(Set([text(c, "a"), c.records["a"]!.others.first?.plaintext.map(shown)]), ["直した", "別の Mac の直し"])
        try s.compact(c, key: k)
        XCTAssertEqual(try files(s, "base").count, 1)
        XCTAssertEqual(s.open(k).records["a"]?.others.count, 1)
    }

    func testCompactingKeepsAnUndecidedDeletion() throws {
        let s = try makeStore(), k = try key(), before = s.open(k)
        try edit(s, before, "a", "直した", on: mac1, at: 0)
        try edit(s, before, "a", nil, on: mac2, at: 10)
        try s.compact(s.open(k), key: k)
        let r = try XCTUnwrap(s.open(k).records["a"])
        XCTAssertNil(r.current.plaintext, "消した印を、黙って落とさない")
        XCTAssertEqual(r.others.first?.plaintext.map(shown), "直した")
        XCTAssertNoThrow(try s.blob("img-1"), "どちらにするか決めるまで、画像も残す")
    }

    /// 資料 `item` に画像を足す(中身が画像を指す)
    private func add(_ s: VaultStore, _ id: String, to item: String, text: String = "画像つき") throws {
        let k = try key(), c = try k.sealAttachment(id: id, itemID: item, plaintext: Data(id.utf8)).ciphertext, now = s.open(k)
        if (try? s.blob(id)) == nil { try s.writeBlob(c, id: id) }
        try s.write([.init(id: item, type: "item", plaintext: Data("\(text)|\(id)".utf8), replaces: now.records[item]?.heads ?? [])],
                    blobs: [.init(id: id, byteSize: c.count, itemID: item)], by: mac1, after: now, key: k)
    }

    func testCompactingRemovesPicturesNobodyPointsAt() throws {
        let s = try makeStore(), k = try key()
        let old = try Data(contentsOf: s.dir.appendingPathComponent("import.vault"))
        try s.compact(s.open(k), key: k)
        try add(s, "img-3", to: "b")
        try add(s, "img-2", to: "b")   // img-3 を外して img-2 にした
        try edit(s, s.open(k), "a", nil, on: mac1)
        XCTAssertTrue(s.open(k).problems.isEmpty)
        try s.compact(s.open(k), key: k)
        XCTAssertEqual(try pictures(s), ["img-2"])
        try old.write(to: s.dir.appendingPathComponent("import.vault"))
        XCTAssertTrue(s.open(k).problems.isEmpty, "消した画像を、足りないと言わない")
    }

    private func pictures(_ s: VaultStore) throws -> [String] { try files(s, "blobs").map(\.lastPathComponent).sorted() }

    /// 消しそこねた画像・落ちてきていない画像も、次の詰め直しで消える
    func testPicturesLeftBehindAreRemovedNextTime() throws {
        let s = try makeStore(), k = try key(), blob = s.dir.appendingPathComponent("blobs/img-1"), keep = try Data(contentsOf: blob)
        try edit(s, s.open(k), "a", nil, on: mac1)
        try s.compact(s.open(k), key: k)
        XCTAssertEqual(try pictures(s), [])
        try keep.write(to: blob)
        XCTAssertTrue(s.open(k).problems.isEmpty)
        try s.compact(s.open(k), key: k)
        XCTAssertEqual(try pictures(s), [])
        try Data().write(to: s.dir.appendingPathComponent("blobs/.img-1.icloud"))
        try s.compact(s.open(k), key: k)
        XCTAssertEqual(try pictures(s), [])
    }

    func testDeletedOnTwoMacsIsReallyDeleted() throws {
        let s = try makeStore(), k = try key(), before = s.open(k)
        try edit(s, before, "a", nil, on: mac1)
        try edit(s, before, "a", nil, on: mac2)
        XCTAssertEqual(s.open(k).records["a"]?.others.count, 0)
        try s.compact(s.open(k), key: k)
        XCTAssertEqual(s.open(k).records["a"]?.others.count, 0)
        XCTAssertNil(text(s.open(k), "a"))
        XCTAssertEqual(try pictures(s), [])
    }

    /// 片方が画像を外し、もう片方が残した:選んだ版が指していれば残る
    func testPicturesFollowTheChosenVersion() throws {
        for keep in [true, false] {
            let s = try makeStore(), k = try key(), before = s.open(k)
            let mac1 = VaultStore.Writer(), mac2 = VaultStore.Writer()
            try edit(s, before, "a", "外した", on: mac1, pictured: false)
            let old = s.open(k)
            try edit(s, before, "a", "残した", on: mac2, at: 1)
            try s.compact(old, key: k)   // もう片方が届く前の見え方で詰め直しても
            XCTAssertEqual(try pictures(s), ["img-1"], "決めるまで残す")
            try edit(s, s.open(k), "a", "決めた", on: mac1, at: 2, pictured: keep)
            XCTAssertEqual(s.open(k).records["a"]?.others.count, 0)
            try s.compact(s.open(k), key: k)
            XCTAssertEqual(try pictures(s), keep ? ["img-1"] : [])
            XCTAssertTrue(s.open(k).problems.isEmpty)
        }
    }

    func testTheFirstSealKeepsPicturesOfLivingItems() throws {
        let s = try makeStore(), k = try key()
        try edit(s, s.open(k), "a", "画像を指さない形", on: mac1, pictured: false)
        try s.compact(s.open(k), key: k)
        XCTAssertEqual(try pictures(s), ["img-1"])
        try s.compact(s.open(k), key: k)
        XCTAssertEqual(try pictures(s), [], "2 回目からは、指していない画像を消す")
    }

    func testNothingIsWrittenBeforeTheKeyIsKnownToFit() throws {
        let s = try makeStore(), wrong = try VaultKey(vaultID: "vault-sample", master: Data(repeating: 9, count: 32)), imp = s.dir.appendingPathComponent("import.vault")
        try FileManager.default.moveItem(at: imp, to: s.dir.appendingPathComponent(".import.vault.icloud"))
        XCTAssertThrowsError(try edit(s, s.open(wrong), "z", "x", on: mac1, key: wrong)) { XCTAssertEqual($0 as? VaultError, .incomplete) }
    }

    func testAPictureNeedsItsItem() throws {
        let s = try makeStore(), k = try key()
        XCTAssertThrowsError(try s.write([], blobs: [.init(id: "img-9", byteSize: 1, itemID: "a")], by: mac1, after: s.open(k), key: k)) { XCTAssertEqual($0 as? VaultError, .strayPicture) }
    }

    func testBringingBackWhatTwoMacsDeleted() throws {
        let s = try makeStore(), k = try key(), before = s.open(k)
        try edit(s, before, "a", nil, on: mac1)
        try edit(s, before, "a", nil, on: mac2)
        try edit(s, s.open(k), "a", "戻した", on: mac1)
        XCTAssertEqual(text(s.open(k), "a"), "戻した")
        XCTAssertEqual(s.open(k).records["a"]?.others.count, 0)
    }

    func testPicturesOfItemsThatArriveLate() throws {
        let s = try makeStore(), k = try key(), before = s.open(k)
        // 消して詰め直したあとに、別の Mac の直しで戻ってきた:画像が無いことを知らせる
        try edit(s, s.open(k), "a", nil, on: mac1)
        try s.compact(s.open(k), key: k)
        try edit(s, before, "a", "遅れて届いた直し", on: mac2)
        let c = s.open(k)
        // 黙って生き返らせず、消した印と並べて、人に決めてもらう
        let r = try XCTUnwrap(c.records["a"])
        XCTAssertEqual(Set(([r.current] + r.others).map { $0.plaintext.map(shown) }), [nil, "遅れて届いた直し"])
        XCTAssertEqual(c.problems.missingBlobs, ["img-1"])
    }

    func testAFileThatCannotBeReadNowIsNotGivenUp() throws {
        let s = try makeStore(), k = try key(), imp = s.dir.appendingPathComponent("import.vault").path
        try FileManager.default.setAttributes([.posixPermissions: 0], ofItemAtPath: imp)
        XCTAssertEqual(s.open(k).problems.unreadable, ["import.vault"])
        XCTAssertThrowsError(try s.compact(s.open(k), key: k))
        try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: imp)
        XCTAssertEqual(text(s.open(k), "a"), "作り物 A")
    }

    /// 詰め直した束がまだ届いていないところで書いた変更が、届いたあとに消えない
    func testWritingBeforeTheBaseArrives() throws {
        let s = try makeStore(), k = try key()
        for i in 1...3 { try edit(s, s.open(k), "a", "\(i)", on: mac1) }
        try s.compact(s.open(k), key: k)
        let base = try XCTUnwrap(files(s, "base").first), away = s.dir.appendingPathComponent("away")
        try FileManager.default.moveItem(at: base, to: away)
        try edit(s, s.open(k), "b", "待っているあいだの変更", on: VaultStore.Writer())
        try FileManager.default.moveItem(at: away, to: base)
        let c = s.open(k), b = try XCTUnwrap(c.records["b"])
        XCTAssertTrue(([b.current] + b.others).contains { $0.plaintext == Data("待っているあいだの変更".utf8) })
        XCTAssertTrue(c.problems.isEmpty)
    }

    func testTwoWritesFromTheSameViewKeepBoth() throws {
        let s = try makeStore(), k = try key(), c = s.open(k)
        try edit(s, c, "a", "1 回目", on: mac1)
        try edit(s, c, "a", "2 回目", on: mac1, at: 1)
        let after = s.open(k)
        XCTAssertEqual([text(after, "a"), after.records["a"]?.others.first.map { shown($0.plaintext!) }], ["2 回目", "1 回目"])
        XCTAssertTrue(after.problems.isEmpty)
    }

    func testCompactingWithAnOldViewKeepsPicturesUsedSince() throws {
        let s = try makeStore(), k = try key(), before = s.open(k)
        try edit(s, before, "a", nil, on: mac1)
        let old = s.open(k)
        try edit(s, before, "a", "戻した", on: mac2)
        try s.compact(old, key: k)
        XCTAssertEqual(try pictures(s), ["img-1"])
        XCTAssertTrue(s.open(k).problems.isEmpty)
    }

    func testAPictureRemovedLongAgoIsNotMissed() throws {
        let s = try makeStore(), k = try key()
        try s.compact(s.open(k), key: k)
        try edit(s, s.open(k), "a", "外した", on: mac1, pictured: false)
        try s.compact(s.open(k), key: k)
        XCTAssertEqual(try pictures(s), [])
        let c = s.open(k)
        try edit(s, c, "a", "1", on: mac1, pictured: false)
        try edit(s, c, "a", "2", on: mac2, pictured: false)
        XCTAssertEqual(s.open(k).records["a"]?.others.count, 1)
        XCTAssertTrue(s.open(k).problems.isEmpty)
    }

    func testTheImportIsSealedOnce() throws {
        let s = try makeStore(), k = try key()
        XCTAssertTrue(s.open(k).needsSealing)
        XCTAssertEqual(s.open(k).imported, .init(records: 3, tombstones: 1, pictures: 1, opened: 3, present: 1))
        try s.compact(s.open(k), key: k)
        XCTAssertFalse(s.open(k).needsSealing)
    }

    func testAWrongKeyNeverDeletes() throws {
        let s = try makeStore(), k = try key(), wrong = try VaultKey(vaultID: k.vaultID, master: Data(repeating: 9, count: 32))
        try edit(s, s.open(k), "a", "直した", on: mac1)
        for _ in 0..<2 {
            XCTAssertThrowsError(try s.compact(s.open(wrong), key: wrong)) { XCTAssertEqual($0 as? VaultError, .incomplete) }
            XCTAssertThrowsError(try edit(s, s.open(wrong), "z", "x", on: mac2, key: wrong)) { XCTAssertEqual($0 as? VaultError, .wrongRecoveryKey) }
            XCTAssertTrue(s.open(k).problems.isEmpty)
            try s.compact(s.open(k), key: k)
        }
    }

    /// 鍵付きの束に入れたあとは、写したままの束が書き換えられて戻ってきても、見ない
    func testAnImportThatComesBackIsIgnored() throws {
        let s = try makeStore(), k = try key(), imp = s.dir.appendingPathComponent("import.vault")
        try s.compact(s.open(k), key: k)
        try Data(#"{"format":"terrier-vault-import-1","vault_id":"vault-sample","records":[],"blobs":[{"id":"x","byte_size":1,"owner_token":"?"}]}"#.utf8).write(to: imp)
        XCTAssertTrue(s.open(k).problems.isEmpty)
        XCTAssertEqual(text(s.open(k), "a"), "作り物 A")
        try s.compact(s.open(k), key: k)
        XCTAssertFalse(FileManager.default.fileExists(atPath: imp.path))
    }

    func testAFolderThatCannotBeOpenedIsNotAbsent() throws {
        let s = try makeStore(), root = s.dir.deletingLastPathComponent().deletingLastPathComponent(), fm = FileManager.default
        try fm.setAttributes([.posixPermissions: 0], ofItemAtPath: s.dir.path)
        defer { try? fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: s.dir.path) }
        guard case .unreadable("vault-sample")? = try VaultStore.all(root: root).first else { return XCTFail("無いことになった") }
    }

    /// 新しい束が iCloud に上がるまで、前のファイルを消さない
    func testNothingIsDeletedBeforeTheUpload() throws {
        var s = try makeStore(); let k = try key()
        s.isUploaded = { _ in false }
        try edit(s, s.open(k), "b", nil, on: mac1)
        try s.compact(s.open(k), key: k)
        XCTAssertTrue(FileManager.default.fileExists(atPath: s.dir.appendingPathComponent("import.vault").path))
        XCTAssertEqual(try files(s, "changes").count, 1)
        XCTAssertTrue(s.open(k).hasLeftovers)
        XCTAssertNil(text(s.open(k), "b"))
        s.isUploaded = { _ in true }
        try s.sweep(s.open(k), key: k)
        XCTAssertFalse(FileManager.default.fileExists(atPath: s.dir.appendingPathComponent("import.vault").path))
        XCTAssertEqual(try files(s, "changes").count, 0)
        XCTAssertFalse(s.open(k).hasLeftovers)
        XCTAssertEqual(text(s.open(k), "a"), "作り物 A")
    }

    func testTwoMacsCompactingLeavesOneBase() throws {
        var s = try makeStore(); let k = try key()
        s.isUploaded = { _ in false }
        let c = s.open(k)
        try s.compact(c, key: k)
        try s.compact(c, key: k)
        XCTAssertEqual(try files(s, "base").count, 2)
        s.isUploaded = { _ in true }
        try s.sweep(s.open(k), key: k)
        XCTAssertEqual(try files(s, "base").count, 1)
        XCTAssertEqual([text(s.open(k), "a"), text(s.open(k), "b")], ["作り物 A", "作り物 B"])
    }

    /// 取り込みを確定したあとで、束が消され、写しに戻された
    func testRollingBackToTheImportIsNoticed() throws {
        let s = try makeStore(), k = try key(), imp = s.dir.appendingPathComponent("import.vault"), old = try Data(contentsOf: imp)
        try s.compact(s.open(k), key: k)
        let seen = s.open(k).clock
        for f in try files(s, "base") { try FileManager.default.removeItem(at: f) }
        try old.write(to: imp)
        let c = s.open(k, remembered: seen)
        XCTAssertTrue(c.problems.mayBeStale)
        XCTAssertThrowsError(try s.compact(c, key: k))
    }

    func testOneChangeCannotHoldARecordTwice() throws {
        let s = try makeStore(), k = try key(), d = VaultStore.Draft(id: "a", type: "item", plaintext: Data(), replaces: [])
        XCTAssertThrowsError(try s.write([d, d], by: mac1, after: s.open(k), key: k)) { XCTAssertEqual($0 as? VaultError, .duplicateID) }
        XCTAssertFalse(FileManager.default.fileExists(atPath: s.dir.appendingPathComponent("changes").path))
    }

    func testOtherVaultsAreNotTouched() throws {
        let a = try makeStore(), b = try makeStore(), k = try key(), other = try VaultKey(vaultID: "another", master: Data(repeating: 1, count: 32))
        XCTAssertThrowsError(try b.compact(a.open(k), key: k)) { XCTAssertEqual($0 as? VaultError, .wrongVault) }
        XCTAssertThrowsError(try b.write([], by: mac1, after: a.open(k), key: k))
        XCTAssertThrowsError(try a.write([], by: mac1, after: a.open(k), key: other))
        XCTAssertTrue(a.open(k).problems.isEmpty && b.open(k).problems.isEmpty)
    }

    func testFoldersAndFilesThatCannotBeReached() throws {
        let s = try makeStore(), k = try key(), fm = FileManager.default
        try edit(s, s.open(k), "a", "直した", on: mac1)
        let changes = s.dir.appendingPathComponent("changes").path
        try fm.setAttributes([.posixPermissions: 0], ofItemAtPath: changes)
        defer { try? fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: changes) }
        XCTAssertEqual(s.open(k).problems.unreadable, ["changes"])
        XCTAssertThrowsError(try s.compact(s.open(k), key: k))
        try fm.moveItem(at: s.dir.appendingPathComponent("blobs/img-1"), to: s.dir.appendingPathComponent("blobs/.img-1.icloud"))
        XCTAssertEqual(s.open(k).problems.waitingBlobs, ["img-1"])
        try fm.moveItem(at: s.dir.appendingPathComponent("key.json"), to: s.dir.appendingPathComponent(".key.json.icloud"))
        guard case .waiting("vault-sample")? = try VaultStore.all(root: s.dir.deletingLastPathComponent().deletingLastPathComponent()).first else { return XCTFail("取り寄せ中の保管庫が、無いことになった") }
    }

    func testNothingReadableIsLeftOnDisk() throws {
        let s = try makeStore(), k = try key()
        try s.write([.init(id: "secret-id", type: "folder", plaintext: Data("ひみつの題".utf8), replaces: [])], by: mac1, after: s.open(k), key: k)
        for f in try files(s, "changes") {
            let d = try Data(contentsOf: f)
            for w in ["ひみつの題", "secret-id", "folder", mac1.id] { XCTAssertNil(d.range(of: Data(w.utf8)), w) }
            XCTAssertNotNil(UUID(uuidString: f.deletingPathExtension().lastPathComponent))
        }
        XCTAssertThrowsError(try s.blob("../key.json"))
    }

    func testAChangeIsNeverOverwritten() throws {
        let s = try makeStore(), u = s.dir.appendingPathComponent("changes/x.vault")
        try VaultStore.place(Data("1".utf8), at: u)
        XCTAssertThrowsError(try VaultStore.place(Data("2".utf8), at: u))
        XCTAssertEqual(try Data(contentsOf: u), Data("1".utf8))
    }

    func testLargeVaultOpensQuickly() throws {
        let s = try makeStore(), k = try key()
        let body = Data(String(repeating: "あ", count: 700).utf8)
        try s.write((0..<20_000).map { .init(id: "r\($0)", type: "item", plaintext: body, replaces: []) }, by: mac1, after: s.open(k), key: k)
        let t = Date()
        XCTAssertEqual(s.open(k).records.count, 20_003)
        print("MEASURE 2 万件を開く \(Int(Date().timeIntervalSince(t) * 1000)) ms(デバッグ)")
    }
}
