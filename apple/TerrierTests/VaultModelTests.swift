import CryptoKit
import SwiftUI
import XCTest
@testable import Terrier
@testable import TerrierKit

/// Touch ID の代わり。控えはメモリーだけ
final class FakeQuickKey: VaultQuickKey, @unchecked Sendable {
    var keys: [String: Data] = [:], fails: VaultQuickKeyError?, isAvailable = true, wait: TimeInterval = 0
    func isEnrolled(_ id: String) -> Bool { keys[id] != nil }
    func enroll(_ id: String, master: Data) throws { keys[id] = Data(master) }
    func unlock(_ id: String, reason: String) throws -> Data {
        if wait > 0 { Thread.sleep(forTimeInterval: wait) }
        if let fails { throw fails }
        guard let k = keys[id] else { throw VaultQuickKeyError.needsRecovery }
        return k
    }
    func forget(_ id: String) { keys[id] = nil }
    var cancels = 0
    func cancel() { cancels += 1 }
}

/// 鍵も中身も作り物
@MainActor
final class VaultModelTests: XCTestCase {
    // 1 行に並べると、2 つのクロージャが取り違えられて同じ値になる(Swift のコンパイラの不具合)
    private let recovery = Data((0..<32).map { UInt8($0) })
    private let master = Data((0..<32).map { 255 - UInt8($0) })
    private var code: String { "nou-v1.sample.\(recovery.base64URL)" }
    private var tmp: URL!
    private var root: URL { tmp.appendingPathComponent("library") }
    private let quick = FakeQuickKey()

    override func setUp() async throws { tmp = FileManager.default.temporaryDirectory.appendingPathComponent("terrier-vault-\(UUID().uuidString)") }
    override func tearDown() async throws { try? FileManager.default.removeItem(at: tmp) }

    private func model() -> VaultModel { VaultModel(quick: quick, stateDir: tmp.appendingPathComponent("state")) }

    /// `more`:足すメモの数(20 件ごとにフォルダを 1 つ)。一覧も本文も、窓に収まらない長さにする
    private func makeVault(more: Int = 0) throws {
        let salt = Data(repeating: 1, count: 16), aad = Data("nou-vault-key|v1|sample".utf8)
        let wrap = HKDF<SHA256>.deriveKey(inputKeyMaterial: SymmetricKey(data: recovery), salt: salt, info: Data("nou-vault-master-key-wrap-v1".utf8), outputByteCount: 32)
        let box = try AES.GCM.seal(master, using: wrap, authenticating: aad)
        let env = VaultEnvelope(version: 1, vaultID: "sample", kdf: "HKDF-SHA-256", salt: salt.base64URL, wrapAlgorithm: "AES-256-GCM", nonce: Data(box.nonce).base64URL,
                                wrappedMasterKey: (box.ciphertext + box.tag).base64URL, authVerifier: "")
        let k = try VaultKey(vaultID: "sample", master: master), dir = root.appendingPathComponent("vault/sample")
        let pic = try k.sealAttachment(id: "pic-1", itemID: "i1", plaintext: WallFixture.picture(900, 600, NSColor(hex: 0x5b7fe0), "1"))
        try VaultStore.place(pic.ciphertext, at: dir.appendingPathComponent("blobs/pic-1"))
        var records: [(String, String, [String: Any])] = [
            ("f1", "folder", ["name": "旅の計画"]), ("f2", "folder", ["name": "宿", "parent_id": "f1"]), ("f3", "item", ["title": "書類", "is_collection": true]),
            ("i1", "item", ["title": "海の近くの架空の宿", "url": "https://example.com/inn", "markdown": "窓が大きい。\n\n- 朝食つき\n- 駅から 10 分", "folder_ids": ["f1"], "created_at": "2026-05-01T09:00:00Z",
                            "tags": [["id": "t1", "name": "候補"]], "attachments": [["id": "pic-1", "filename": "room.jpg", "content_type": "image/jpeg", "nonce": pic.nonce]]]),
            ("n1", "note", ["title": "持ち物", "markdown": "作り物のメモ", "folder_ids": ["f1"], "created_at": "2026-05-02T09:00:00Z"]),
            ("n2", "note", ["title": "どこにも入れていないメモ", "markdown": "", "created_at": "2026-05-03T09:00:00Z"]),
            ("r1", "item_relation", ["source_item_id": "i1", "target_item_id": "n1", "relation_type": "references"]),
        ]
        for i in 0..<more {
            if i % 20 == 0 { records.append(("mf\(i / 20)", "folder", ["name": "作り物のフォルダ \(i / 20)"])) }
            records.append(("m\(i)", "note", ["title": "作り物のメモ \(i)", "markdown": String(repeating: "作り物の長い本文。", count: 40) + "\n\n", "folder_ids": [i % 3 == 0 ? "f1" : "mf\(i / 20)"], "created_at": "2026-05-02T09:00:00Z"]))
        }
        let rows = try records.map { id, type, j -> [String: Any] in
            let s = try k.sealRecord(id: id, type: type, plaintext: JSONSerialization.data(withJSONObject: j))
            return ["id": id, "record_type": type, "nonce": s.nonce, "ciphertext": s.ciphertext, "crypto_version": 1, "schema_version": 1, "tombstone": 0, "updated_at": "2026-05-04T09:00:00.000Z", "version": 1]
        }
        let body: [String: Any] = ["format": "terrier-vault-import-1", "vault_id": "sample", "records": rows, "blobs": [["id": "pic-1", "byte_size": pic.ciphertext.count, "owner_token": k.ownerToken(itemID: "i1")]]]
        try VaultStore.place(JSONSerialization.data(withJSONObject: body), at: dir.appendingPathComponent("import.vault"))
        try VaultStore.place(JSONEncoder().encode(env), at: dir.appendingPathComponent("key.json"))
    }

    /// いま見えている数で確定する
    private func seal(_ m: VaultModel) async { if let i = m.imported { await m.seal(i) } }

    private func opened() async throws -> VaultModel {
        try makeVault()
        let m = model()
        m.look(root: root)
        await m.open(recovery: code)
        XCTAssertEqual(m.state, .open, m.message ?? "")
        return m
    }

    func testOpenBrowseClose() async throws {
        let m = try await opened()
        XCTAssertTrue(m.problems.isEmpty)
        XCTAssertEqual(m.folder, m.library?.roots.first)
        m.folder = "f1"
        XCTAssertEqual(m.shown.map(\.title), ["海の近くの架空の宿", "持ち物", "宿"])
        m.folder = nil
        XCTAssertEqual(m.shown.map(\.id), ["n2"])
        m.go(to: "i1")
        XCTAssertEqual([m.folder, m.selection], ["f1", "i1"])
        let picture = try XCTUnwrap(m.selected?.pictures.first)
        let image = await m.picture(picture, of: "i1")
        XCTAssertNotNil(image)
        m.search = "朝食"
        XCTAssertEqual(m.shown.map(\.id), ["i1"])
        m.tag = "候補"
        XCTAssertEqual(m.search, ""); XCTAssertEqual(m.shown.map(\.id), ["i1"])
        // 「フォルダの外」を選んだまま読み直しても、選んでいるものが変わらない
        m.tag = nil; m.folder = nil; m.selection = "n2"
        await m.reload()
        XCTAssertNil(m.folder); XCTAssertEqual(m.selection, "n2")
        let closings = m.closings
        m.close()
        XCTAssertGreaterThan(m.closings, closings)
        XCTAssertEqual(m.state, .closed)
        XCTAssertNil(m.library); XCTAssertNil(m.selected); XCTAssertEqual(m.search, ""); XCTAssertTrue(m.shown.isEmpty)
        let gone = await m.picture(picture, of: "i1")
        XCTAssertNil(gone, "閉じたら、画像も出さない")
    }

    /// 写したままの束は、人が数を確かめて押すまで、そのまま残る
    func testSealingWaitsForThePerson() async throws {
        let m = try await opened(), dir = root.appendingPathComponent("vault/sample"), fm = FileManager.default
        XCTAssertEqual(m.imported, .init(records: 7, tombstones: 0, pictures: 1, opened: 7, present: 1))
        await m.reload()
        m.close(); await m.openWithTouchID()
        XCTAssertTrue(fm.fileExists(atPath: dir.appendingPathComponent("import.vault").path))
        // 画像が欠けていたら、押せない
        let blob = dir.appendingPathComponent("blobs/pic-1"), away = tmp.appendingPathComponent("pic")
        try fm.moveItem(at: blob, to: away)
        await m.reload()
        XCTAssertFalse(m.canSeal)
        await seal(m)
        XCTAssertTrue(fm.fileExists(atPath: dir.appendingPathComponent("import.vault").path))
        try fm.moveItem(at: away, to: blob)
        await m.reload()
        XCTAssertTrue(m.canSeal)
        let before = m.library?.entries.count
        await seal(m)
        XCTAssertNil(m.imported); XCTAssertEqual(m.library?.entries.count, before); XCTAssertTrue(m.problems.isEmpty)
        XCTAssertFalse(fm.fileExists(atPath: dir.appendingPathComponent("import.vault").path))
        XCTAssertEqual(try fm.contentsOfDirectory(atPath: dir.appendingPathComponent("base").path).count, 1)
    }

    /// 置き場に書けなくても、眺められる
    func testReadOnlyLibraryStillOpens() async throws {
        try makeVault()
        let dir = root.appendingPathComponent("vault/sample").path, fm = FileManager.default
        try fm.setAttributes([.posixPermissions: 0o500], ofItemAtPath: dir)
        defer { try? fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: dir) }
        let m = model(); m.look(root: root)
        await m.open(recovery: code)
        XCTAssertEqual(m.state, .open); XCTAssertEqual(m.library?.entries.isEmpty, false)
        await seal(m)
        XCTAssertTrue(m.message?.contains("確定できなかった") ?? false); XCTAssertNotNil(m.imported); XCTAssertEqual(m.library?.entries.isEmpty, false)
        try fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: dir)
        await seal(m)
        XCTAssertNil(m.message, "うまくいったら、前の知らせを残さない"); XCTAssertNil(m.imported)
    }

    /// 読めない保管庫が隣にあっても、開けるものを開く
    func testABrokenNeighbourDoesNotHideTheVault() async throws {
        try makeVault()
        try VaultStore.place(Data("壊れた".utf8), at: root.appendingPathComponent("vault/a-old/key.json"))
        let m = model(); m.look(root: root)
        XCTAssertEqual([m.state], [.closed]); XCTAssertEqual(m.otherVaults, 1)
        await m.open(recovery: code)
        XCTAssertEqual(m.state, .open)
    }

    /// 正しい Recovery Key なら、ファイルが壊れていても開いて、壊れていると知らせる
    func testADamagedImportIsNotBlamedOnTheKey() async throws {
        try makeVault()
        try Data("壊れた".utf8).write(to: root.appendingPathComponent("vault/sample/import.vault"))
        let m = model(); m.look(root: root)
        await m.open(recovery: code)
        XCTAssertEqual(m.state, .open); XCTAssertEqual(m.problems.damagedFiles, ["import.vault"]); XCTAssertFalse(m.canSeal)
    }

    /// 数を見せたあとに中身が変わったら、確定しない
    func testSealsOnlyWhatWasShown() async throws {
        let m = try await opened(), imp = root.appendingPathComponent("vault/sample/import.vault")
        var j = try XCTUnwrap(JSONSerialization.jsonObject(with: Data(contentsOf: imp)) as? [String: Any])
        j["records"] = Array(try XCTUnwrap(j["records"] as? [Any]).dropLast())
        try JSONSerialization.data(withJSONObject: j).write(to: imp)
        let shown = try XCTUnwrap(m.imported)
        await m.seal(shown)
        XCTAssertNotNil(m.message); XCTAssertEqual(m.imported?.records, 6)
        // 確かめているあいだに読み直して、画面の数が変わった
        await m.seal(shown)
        XCTAssertNotNil(m.message); XCTAssertNotNil(m.imported)
        XCTAssertTrue(FileManager.default.fileExists(atPath: imp.path))
    }

    /// 確定はできて、前のファイルの片付けだけができなかった
    func testSealedEvenIfTidyingFails() async throws {
        let m = try await opened(), dir = root.appendingPathComponent("vault/sample"), fm = FileManager.default
        try fm.createDirectory(at: dir.appendingPathComponent("base"), withIntermediateDirectories: true)
        try fm.setAttributes([.posixPermissions: 0o500], ofItemAtPath: dir.path)
        defer { try? fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: dir.path) }
        await seal(m)
        XCTAssertNil(m.imported); XCTAssertNil(m.message); XCTAssertTrue(m.untidy)
        try fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: dir.path)
        await m.reload()
        XCTAssertFalse(m.untidy)
        XCTAssertFalse(fm.fileExists(atPath: dir.appendingPathComponent("import.vault").path))
    }

    /// 控えの鍵が、いまの保管庫と合わない
    func testAStaleTouchIDKeyAsksForTheRecoveryKey() async throws {
        let m = try await opened()
        m.close()
        quick.keys["sample"] = Data(repeating: 3, count: 32)
        await m.openWithTouchID()
        XCTAssertEqual(m.state, .closed); XCTAssertTrue(m.message?.contains("Recovery Key") ?? false)
        await m.open(recovery: code)
        XCTAssertEqual(m.state, .open); XCTAssertEqual(quick.keys["sample"], master, "包み直す")
    }

    /// 開いたままでも、iCloud から届いたら出る
    func testFilesThatArriveWhileOpen() async throws {
        try makeVault()
        let dir = root.appendingPathComponent("vault/sample"), fm = FileManager.default
        try fm.moveItem(at: dir.appendingPathComponent("import.vault"), to: tmp.appendingPathComponent("away"))
        try Data().write(to: dir.appendingPathComponent(".import.vault.icloud"))
        let m = model(); m.fetchEvery = .milliseconds(100); m.look(root: root)
        await m.open(recovery: code)
        XCTAssertEqual(m.state, .open); XCTAssertEqual(m.library?.entries.count, 0); XCTAssertEqual(m.problems.waiting.count, 1)
        try fm.removeItem(at: dir.appendingPathComponent(".import.vault.icloud"))
        try fm.moveItem(at: tmp.appendingPathComponent("away"), to: dir.appendingPathComponent("import.vault"))
        for _ in 0..<50 where m.library?.entries.isEmpty != false { try await Task.sleep(for: .milliseconds(50)) }
        XCTAssertGreaterThan(m.library?.entries.count ?? 0, 3); XCTAssertTrue(m.problems.isEmpty)
        XCTAssertTrue(m.canSeal)
    }

    /// 閉じたあとは、借りていた鍵も使えない
    func testAClosedKeyCannotBeUsed() throws {
        let h = VaultKeyHolder(try VaultKey(vaultID: "sample", master: master))
        XCTAssertNotNil(h.use { $0.vaultID })
        h.clear()
        XCTAssertNil(h.use { $0.vaultID })
    }

    func testTouchIDAfterTheFirstTime() async throws {
        let m = try await opened()
        XCTAssertEqual(quick.keys["sample"], master)
        m.close()
        XCTAssertTrue(m.canUseTouchID)
        await m.openWithTouchID()
        XCTAssertEqual(m.state, .open)
        m.close()
        quick.fails = .cancelled
        await m.openWithTouchID()
        XCTAssertEqual(m.state, .closed); XCTAssertNil(m.message)
        quick.fails = .needsRecovery
        await m.openWithTouchID()
        XCTAssertTrue(m.message?.contains("Recovery Key") ?? false)
    }

    func testWrongKeys() async throws {
        XCTAssertNotEqual(master, recovery)
        try makeVault()
        let m = model(); m.look(root: root)
        for bad in ["でたらめ", "nou-v1.sample.\(master.base64URL)", "nou-v1.other.\(recovery.base64URL)"] {
            await m.open(recovery: bad)
            XCTAssertEqual(m.state, .closed, bad); XCTAssertNotNil(m.message); XCTAssertTrue(quick.keys.isEmpty)
            XCTAssertFalse(m.message?.contains(bad) ?? true, "入れた文字を出さない")
        }
    }

    func testClosingWhileOpening() async throws {
        let m = try await opened()
        m.close()
        quick.wait = 0.3
        async let opening: Void = m.openWithTouchID()
        try await Task.sleep(for: .milliseconds(100))
        XCTAssertEqual(m.state, .opening)
        m.close()   // 画面のロックなど
        XCTAssertEqual(quick.cancels, 1, "認証の画面をしまう")
        await opening
        XCTAssertEqual(m.state, .closed); XCTAssertNil(m.library)
    }

    func testClosesWhenLeft() async throws {
        let m = try await opened()
        NSWorkspace.shared.notificationCenter.post(name: NSWorkspace.willSleepNotification, object: nil)
        XCTAssertEqual(m.state, .closed)
        m.idleLimit = 0.2
        await m.openWithTouchID()
        XCTAssertEqual(m.state, .open)
        try await Task.sleep(for: .milliseconds(600))
        XCTAssertEqual(m.state, .closed); XCTAssertNotNil(m.message)
        m.idleLimit = 600
        await m.openWithTouchID()
        m.look(root: tmp.appendingPathComponent("other"))
        XCTAssertEqual(m.state, .none, "置き場を替えたら閉じる")
    }

    /// 開いて眺めたあと、置き場にもこの Mac の控えにも、読める中身が無い
    func testNothingReadableIsLeft() async throws {
        let m = try await opened()
        m.go(to: "i1")
        _ = await m.picture(try XCTUnwrap(m.selected?.pictures.first), of: "i1")
        m.close()
        let e = try XCTUnwrap(FileManager.default.enumerator(at: tmp, includingPropertiesForKeys: [.isRegularFileKey]))
        var n = 0
        for case let u as URL in e where (try u.resourceValues(forKeys: [.isRegularFileKey])).isRegularFile == true {
            n += 1
            let d = try Data(contentsOf: u)
            for w in ["架空の宿", "旅の計画", "朝食", "候補", "example.com", "room.jpg"] { XCTAssertNil(d.range(of: Data(w.utf8)), "\(w) が \(u.lastPathComponent) にある") }
            XCTAssertNil(d.range(of: master)); XCTAssertNil(d.range(of: recovery))
        }
        XCTAssertGreaterThan(n, 2)
    }

    private func editable() async throws -> VaultModel {
        let m = try await opened()
        XCTAssertFalse(m.canEdit, "確定するまでは直さない")
        await seal(m)
        XCTAssertTrue(m.canEdit)
        return m
    }

    func testAddEditTakeOutPurge() async throws {
        let m = try await editable()
        m.folder = "f1"
        m.add(folder: false)
        XCTAssertFalse(m.isDirty)
        m.draft?.title = "作り物の新しいメモ"
        await m.save()
        XCTAssertNil(m.draft); XCTAssertEqual(m.selected?.title, "作り物の新しいメモ"); XCTAssertEqual(m.folder, "f1"); XCTAssertNil(m.message)
        m.go(to: "i1")
        await m.edit("i1")
        m.draft?.markdown = "直した本文"
        await m.save()
        XCTAssertEqual(m.selected?.markdown, "直した本文"); XCTAssertEqual(m.selected?.pictures.count, 1); XCTAssertTrue(m.problems.isEmpty)
        await m.takeOut(try XCTUnwrap(m.selected))
        XCTAssertNil(m.library?.entries["i1"]); XCTAssertTrue(m.message?.contains("外に出した") ?? false)
        XCTAssertEqual(try FileManager.default.subpathsOfDirectory(atPath: root.appendingPathComponent("items").path).filter { $0.hasSuffix(".md") }.count, 1)
        await m.delete(try XCTUnwrap(m.library?.entries["f1"]))
        XCTAssertTrue(m.message?.contains("空にする") ?? false); XCTAssertNotNil(m.library?.entries["f1"])
        await m.purge()
        XCTAssertFalse(m.waitingToPurge)
        XCTAssertEqual(try FileManager.default.contentsOfDirectory(atPath: root.appendingPathComponent("vault/sample/changes").path), [])
        XCTAssertEqual(try FileManager.default.contentsOfDirectory(atPath: root.appendingPathComponent("vault/sample/blobs").path), [])
    }

    /// 書いている途中で画面がロックされても、書きかけを失わない。控えは暗号文だけ
    func testAnUnfinishedDraftSurvivesTheLock() async throws {
        let m = try await editable(), file = tmp.appendingPathComponent("state/sample.draft"), fm = FileManager.default
        await m.edit("n1")
        m.close()
        XCTAssertFalse(fm.fileExists(atPath: file.path), "直していなければ、控えない")
        await m.openWithTouchID()
        await m.edit("n1")
        m.draft?.markdown = "書きかけの作り物"
        m.close()
        XCTAssertNil(m.draft)
        XCTAssertNil(try Data(contentsOf: file).range(of: Data("書きかけ".utf8)))
        await m.openWithTouchID()
        XCTAssertEqual(m.draft?.markdown, "書きかけの作り物"); XCTAssertTrue(m.isDirty); XCTAssertNotNil(m.message)
        await m.save()
        XCTAssertEqual(m.library?.entries["n1"]?.markdown, "書きかけの作り物"); XCTAssertFalse(fm.fileExists(atPath: file.path))
    }

    /// 書けなかったら、書きかけは画面に残る
    func testAFailedSaveKeepsTheDraft() async throws {
        let m = try await editable(), dir = root.appendingPathComponent("vault/sample/changes").path, fm = FileManager.default
        try fm.createDirectory(atPath: dir, withIntermediateDirectories: true)
        await m.edit("n1")
        m.draft?.title = "直した題"
        try fm.setAttributes([.posixPermissions: 0o500], ofItemAtPath: dir)
        await m.save()
        XCTAssertEqual(m.draft?.title, "直した題"); XCTAssertNotNil(m.message)
        try fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: dir)
        await m.save()
        XCTAssertNil(m.draft); XCTAssertNil(m.message); XCTAssertEqual(m.library?.entries["n1"]?.title, "直した題")
    }

    /// 保存の途中で閉じても、保存できた書きかけを「まだ保存していない」と戻さない
    func testClosingDuringASave() async throws {
        let m = try await editable(), file = tmp.appendingPathComponent("state/sample.draft"), fm = FileManager.default
        m.add(folder: false)
        m.draft?.title = "途中で閉じる"
        let d = try XCTUnwrap(m.draft)
        async let saving: Void = m.save()
        while !m.busy { await Task.yield() }
        m.close()
        await saving
        await m.openWithTouchID()
        XCTAssertNil(m.draft); XCTAssertFalse(fm.fileExists(atPath: file.path))
        XCTAssertEqual(m.library?.entries[d.id]?.title, "途中で閉じる"); XCTAssertEqual(m.library?.entries[d.id]?.hasOtherVersions, false)
        // 保存が終わるのを待たずに、すぐ開き直した
        await m.edit(d.id)
        m.draft?.title = "すぐ開き直す"
        async let again: Void = m.save()
        while !m.busy { await Task.yield() }
        m.close()
        await m.openWithTouchID()
        await again
        XCTAssertNil(m.draft); XCTAssertEqual(m.library?.entries[d.id]?.title, "すぐ開き直す"); XCTAssertEqual(m.library?.entries[d.id]?.hasOtherVersions, false)
        // アプリが終わって、控えだけが残ったとき
        m.close()
        let last = try await savedDraft(m, d.id)
        try last.sealed(VaultKey(vaultID: "sample", master: master)).write(to: file)
        await m.openWithTouchID()
        XCTAssertNil(m.draft); XCTAssertFalse(fm.fileExists(atPath: file.path))
    }

    /// 保存した書きかけを返して、閉じる
    private func savedDraft(_ m: VaultModel, _ id: String) async throws -> VaultDraft {
        await m.openWithTouchID()
        await m.edit(id)
        m.draft?.markdown = "もう一度"
        let d = try XCTUnwrap(m.draft)
        await m.save()
        m.close()
        return d
    }

    /// いちばん上のフォルダも、一覧で何も選んでいなければ直せる
    func testTheOpenFolderCanBeEdited() async throws {
        let m = try await editable()
        m.folder = "f3"
        XCTAssertNil(m.selected); XCTAssertEqual(m.target?.id, "f3")
        await m.edit("f3"); m.draft?.title = "直した書類"; await m.save()
        XCTAssertEqual(m.target?.title, "直した書類")
        await m.delete(try XCTUnwrap(m.target))
        XCTAssertNil(m.library?.entries["f3"])
        m.search = "旅"
        XCTAssertNil(m.target)
    }

    /// カンマの入ったタグを、欄を開いただけで割らない
    func testOpeningTheFormKeepsTags() async throws {
        let m = try await editable()
        await m.edit("n1")
        m.draft?.tags = ["東京、大阪", "a, b"]
        try await SnapshotTests().renderLoaded(TagsField(tags: Binding(get: { m.draft?.tags ?? [] }, set: { m.draft?.tags = $0 })), size: CGSize(width: 400, height: 60), name: "mac-vault-tags.png")
        XCTAssertEqual(m.draft?.tags, ["東京、大阪", "a, b"])
    }

    /// 控えを書けないときは、人が閉じようとしても閉じない。ロックでは閉じて、失ったことを知らせる
    func testADraftThatCannotBeKept() async throws {
        let m = try await editable(), state = tmp.appendingPathComponent("state").path, fm = FileManager.default
        await m.edit("n1")
        m.draft?.title = "控えられない"
        try fm.setAttributes([.posixPermissions: 0o500], ofItemAtPath: state)
        defer { try? fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: state) }
        m.closeByPerson()
        XCTAssertEqual(m.state, .open); XCTAssertEqual(m.draft?.title, "控えられない"); XCTAssertNotNil(m.message)
        m.close()
        m.close()   // 続けてスリープした
        XCTAssertEqual(m.state, .closed); XCTAssertTrue(m.message?.contains("控えられなかった") ?? false)
    }

    /// 詰め直しを書けなかったら、捨てたとは言わない
    func testAFailedPurgeIsNotCalledDone() async throws {
        let m = try await editable(), base = root.appendingPathComponent("vault/sample/base").path, fm = FileManager.default
        await m.delete(try XCTUnwrap(m.library?.entries["n2"]))
        try fm.setAttributes([.posixPermissions: 0o500], ofItemAtPath: base)
        await m.purge()
        XCTAssertFalse(m.waitingToPurge); XCTAssertTrue(m.message?.contains("書けなかった") ?? false)
        try fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: base)
        await m.purge()
        XCTAssertTrue(m.message?.contains("捨てた") ?? false)
    }

    func testTrialUsesAFakeKeyOnly() async throws {
        let m = model()
        await m.tryTouchID()
        XCTAssertEqual(m.trial, "Touch ID で開けた(作り物の鍵)")
        XCTAssertTrue(quick.keys.isEmpty)
    }

    /// 本物の Secure Enclave:認証なしでは開かない。画面は出さない(控えの読み書きと、消すことだけ)
    func testSecureEnclaveKeepsTheKeyWrapped() throws {
        let q = SecureEnclaveQuickKey(dir: tmp)
        do { try q.enroll("sample", master: master) } catch { throw XCTSkip("Secure Enclave が使えない(画面のロック中・仮想の Mac など): \(error)") }
        XCTAssertTrue(q.isEnrolled("sample"))
        let d = try Data(contentsOf: tmp.appendingPathComponent("sample.key"))
        XCTAssertNil(d.range(of: master)); XCTAssertNil(String(decoding: d, as: UTF8.self).range(of: master.base64EncodedString()))
        q.forget("sample")
        XCTAssertFalse(q.isEnrolled("sample"))
        XCTAssertThrowsError(try q.unlock("sample", reason: "")) { XCTAssertEqual($0 as? VaultQuickKeyError, .needsRecovery) }
        XCTAssertThrowsError(try q.enroll("../x", master: master))
    }

    func testRender() async throws {
        let snap = SnapshotTests(), size = CGSize(width: 1240, height: 760)
        try makeVault()
        let m = model(); m.look(root: root)
        try await snap.renderLoaded(VaultView(vault: m, root: root), size: size, name: "mac-vault-closed-light.png")
        m.look(root: root)
        await m.open(recovery: code)
        m.go(to: "i1")
        try await snap.renderLoaded(VaultView(vault: m, root: root), size: size, name: "mac-vault-seal-light.png")
        m.look(root: root)
        if m.state != .open { await m.open(recovery: code) }
        await seal(m); m.go(to: "i1")
        try await snap.renderLoaded(VaultView(vault: m, root: root), size: size, name: "mac-vault-open-light.png")
        m.look(root: root)
        if m.state != .open { await m.open(recovery: code); m.go(to: "i1") }
        try await snap.renderLoaded(VaultView(vault: m, root: root), size: size, name: "mac-vault-open-dark.png", dark: true)
        m.look(root: root)
        if m.state != .open { await m.open(recovery: code); m.go(to: "i1") }
        await m.edit("i1")
        try await snap.renderLoaded(VaultView(vault: m, root: root), size: size, name: "mac-vault-edit-light.png")
    }

    // MARK: 窓に収まる

    /// 本物の画面(サイドバーと右の面)を窓に入れて、描いたあとの場所を測る。収まらないものを、ことばで返す
    private func misfits(_ lib: LibraryModel, _ size: CGSize, parts: [String]) async throws -> [String] {
        let host = NSHostingView(rootView: RootView(model: lib).frame(minWidth: 960, minHeight: 560))
        let win = NSWindow(contentRect: CGRect(origin: .zero, size: size), styleMask: [.titled, .resizable, .fullSizeContentView], backing: .buffered, defer: false)
        win.isReleasedWhenClosed = false
        win.contentView = host
        for _ in 0..<8 { win.setContentSize(size); host.layoutSubtreeIfNeeded(); try await Task.sleep(for: .milliseconds(60)) }
        defer { win.contentView = nil }
        var out: [String] = [], found: [String: CGRect] = [:], splits: [CGRect] = []
        func walk(_ v: NSView) {
            let r = v.convert(v.bounds, to: nil)
            if let n = v.identifier?.rawValue, n.hasPrefix("vault-") { found[n] = r }
            if v is NSSplitView { splits.append(r) }
            v.subviews.forEach(walk)
        }
        walk(host)
        // 最小の窓は、画面の最小(560)にツールバーの分を足した高さになる。それより高くなったら、中身が窓を押し広げている
        let window = host.convert(host.bounds, to: nil).insetBy(dx: -1, dy: -1)
        if host.frame.height > size.height + 1, host.frame.height - host.safeAreaInsets.top > size.height + 1 { out.append("画面全体の高さ \(Int(host.frame.height))") }
        if splits.isEmpty { out.append("NavigationSplitView が見つからない") }
        for r in splits where !window.contains(r) { out.append("サイドバーと右の面の高さ \(Int(r.height))(下端 \(Int(r.minY)))") }
        for p in ["vault-sidebar"] + parts {
            guard let r = found[p] else { out.append("\(p) が無い"); continue }
            if !window.contains(r) || r.height < 20 || r.width < 100 { out.append("\(p) が y \(Int(r.minY))〜\(Int(r.maxY))・幅 \(Int(r.width))") }
        }
        return out
    }

    /// 窓を狭めたときに画面が求める、いちばん小さい高さ
    private func leastHeight(_ lib: LibraryModel) -> CGFloat {
        [0, 300, 660].map { NSHostingController(rootView: VaultView(vault: lib.vault, root: lib.root)).sizeThatFits(in: CGSize(width: $0, height: 0)).height }.max() ?? 0
    }

    private static let windows = [CGSize(width: 960, height: 560), CGSize(width: 1700, height: 1100)]
    private static let columns = ["vault-folders", "vault-list", "vault-detail"]

    private func library() -> LibraryModel {
        let lib = LibraryModel(cacheDir: tmp.appendingPathComponent("cache"), defaults: UserDefaults(suiteName: "terrier-vault-\(UUID().uuidString)")!,
                               env: ["TERRIER_ROOT": root.path], configFile: nil, vault: model(), stateDir: tmp.appendingPathComponent("handed"))
        lib.show(.vault)
        lib.vault.look(root: lib.root)
        return lib
    }

    private func check(_ what: String, _ lib: LibraryModel, parts: [String], line: UInt = #line, prepare: () async throws -> Void) async throws {
        for size in Self.windows {
            try await prepare()   // 前の窓がしまわれると、保管庫は閉じる
            let least = leastHeight(lib)
            XCTAssertLessThanOrEqual(least, 560, "\(what):求める最小の高さが、最小の窓を越える", line: line)
            try await prepare()
            let bad = try await misfits(lib, size, parts: parts)
            XCTAssertEqual(bad, [], "\(what):\(Int(size.width))x\(Int(size.height)) の窓に収まらない", line: line)
            try await Task.sleep(for: .milliseconds(100))
        }
    }

    /// 取り込みを確定する前の帯(長い説明)があっても、画面は窓の高さを越えない
    func testAnUnsealedVaultFitsTheWindow() async throws {
        try makeVault(more: 600)
        let lib = library(), m = lib.vault
        try await check("確定の前", lib, parts: ["vault-seal"] + Self.columns) {
            if m.state != .open { await m.open(recovery: code) }
            XCTAssertEqual(m.state, .open); XCTAssertNotNil(m.imported)
            m.go(to: "i1")
        }
    }

    /// 閉じた画面・知らせの帯・確定のあと・編集も、同じに測る
    func testOtherVaultScreensFitTheWindow() async throws {
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
        let none = library()
        try await check("保管庫が無い", none, parts: []) { XCTAssertEqual(none.vault.state, .none) }
        try makeVault(more: 600)
        let lib = library(), m = lib.vault, dir = root.appendingPathComponent("vault/sample"), fm = FileManager.default
        try await check("閉じた画面", lib, parts: ["vault-gate"]) {
            m.close()
            await m.open(recovery: "nou-v1.other.\(recovery.base64URL)")
            XCTAssertEqual(m.state, .closed); XCTAssertNotNil(m.message)
        }
        func open() async { if m.state != .open { await m.open(recovery: code) }; m.go(to: "i1") }
        // 画像が無く、届いていない変更もある
        let blob = dir.appendingPathComponent("blobs/pic-1"), away = tmp.appendingPathComponent("pic"), late = dir.appendingPathComponent("changes/.late.vault.icloud")
        try fm.moveItem(at: blob, to: away)
        try fm.createDirectory(at: late.deletingLastPathComponent(), withIntermediateDirectories: true)
        try Data().write(to: late)
        try await check("知らせの帯", lib, parts: ["vault-notices", "vault-seal"] + Self.columns) {
            await open()
            await m.reload()
            XCTAssertFalse(m.problems.isEmpty); XCTAssertNotNil(m.imported)
        }
        try fm.moveItem(at: away, to: blob)
        try fm.removeItem(at: late)
        await open(); await m.reload(); await seal(m)
        XCTAssertNil(m.imported)
        try await check("確定のあと", lib, parts: Self.columns) { await open() }
        try await check("編集", lib, parts: Self.columns) { await open(); if m.draft == nil { await m.edit("i1") }; XCTAssertNotNil(m.draft) }
    }
}
