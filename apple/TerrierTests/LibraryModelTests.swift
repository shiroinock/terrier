import Foundation
import XCTest
import TerrierKit
@testable import Terrier

@MainActor
final class LibraryModelTests: XCTestCase {
    func makeModel(env: [String: String], cache: URL) -> LibraryModel {
        // 実のホームの設定(~/.config/terrier/config.toml)と UserDefaults を読まない
        LibraryModel(cacheDir: cache, defaults: UserDefaults(suiteName: "terrier-test-\(UUID().uuidString)")!, env: env, configFile: nil)
    }

    func tempDir() throws -> URL {
        let tmp = FileManager.default.temporaryDirectory.appendingPathComponent("terrier-app-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: tmp, withIntermediateDirectories: true)
        addTeardownBlock { try? FileManager.default.removeItem(at: tmp) }
        return tmp
    }

    func fixture(into tmp: URL) throws -> URL {
        let src = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent().deletingLastPathComponent()
            .appendingPathComponent("TerrierKit/Tests/TerrierKitTests/Fixtures/library")
        let dst = tmp.appendingPathComponent("library")
        try FileManager.default.copyItem(at: src, to: dst)
        return dst
    }

    func testNoRootByDefault() async throws {
        let m = makeModel(env: [:], cache: try tempDir().appendingPathComponent("cache"))
        XCTAssertNil(m.root, "既定の置き場は無い")
        await m.reloadIndex()
        XCTAssertNil(m.manifest)
    }

    func testEmptyRootReportsNoIndex() async throws {
        let tmp = try tempDir()
        let m = makeModel(env: ["TERRIER_ROOT": tmp.path], cache: tmp.appendingPathComponent("cache"))
        await m.reloadIndex()
        XCTAssertNil(m.manifest)
        XCTAssertNotNil(m.problem)
        XCTAssertTrue(m.items.isEmpty)
    }

    func testHalfSyncedIndexKeepsThePreviousOneAndRecovers() async throws {
        let tmp = try tempDir()
        let root = try fixture(into: tmp)
        let m = makeModel(env: ["TERRIER_ROOT": root.path], cache: tmp.appendingPathComponent("cache"))
        await m.reloadIndex()
        XCTAssertEqual(m.items.count, 4)
        XCTAssertNil(m.problem)

        // manifest が先に届き、library.sqlite がまだ古い(同じ大きさ・別の中身)状態
        let lib = root.appendingPathComponent("index/library.sqlite")
        let mf = root.appendingPathComponent("index/manifest.json")
        let goodLib = try Data(contentsOf: lib)
        let goodMf = try String(contentsOf: mf, encoding: .utf8)
        let old = try Manifest.read(from: mf).files["library.sqlite"]!
        var bad = goodLib
        bad[bad.count - 1] ^= 0xff   // 大きさは同じで、中身が違う
        try bad.write(to: lib)
        try goodMf.replacingOccurrences(of: old.sha256, with: String(repeating: "a", count: 64))
            .write(to: mf, atomically: true, encoding: .utf8)
        await m.reloadIndex()
        XCTAssertNotNil(m.problem, "合わない索引は使わず、問題を出す")
        XCTAssertEqual(m.items.count, 4, "前の索引は使い続ける")

        // 絞り込みを変えても、同期の問題の表示は消えない
        m.filter = .all
        XCTAssertNotNil(m.problem)
        await m.reloadIndex()          // 同じ失敗は繰り返さないが、表示は残る
        XCTAssertNotNil(m.problem)

        // 本体が届いて揃う(同じ大きさ)と、直る
        try goodLib.write(to: lib)
        try goodMf.write(to: mf, atomically: true, encoding: .utf8)
        await m.reloadIndex()
        XCTAssertNil(m.problem)
        XCTAssertEqual(m.items.count, 6)
    }

    func testFirstLoadFailureStaysOnTheProblemScreen() async throws {
        let tmp = try tempDir()
        let root = try fixture(into: tmp)
        let lib = root.appendingPathComponent("index/library.sqlite")
        var bad = try Data(contentsOf: lib)
        bad[bad.count - 1] ^= 0xff   // 大きさは同じで、中身が違う(同期の途中)
        try bad.write(to: lib)
        let m = makeModel(env: ["TERRIER_ROOT": root.path], cache: tmp.appendingPathComponent("cache"))
        await m.reloadIndex()
        XCTAssertNil(m.manifest)
        XCTAssertNotNil(m.problem)
        await m.reloadIndex()          // 同じ失敗は繰り返さない。それでも、空の一覧に切り替えない
        XCTAssertNil(m.manifest, "一度も開けていないときは、開けない索引の画面のまま")
        XCTAssertNotNil(m.problem)
    }

    func testSavingPatchesTheListAndWritesOnlyTheChangedKeys() async throws {
        let tmp = try tempDir()
        let root = try fixture(into: tmp)
        let m = makeModel(env: ["TERRIER_ROOT": root.path], cache: tmp.appendingPathComponent("cache"))
        await m.reloadIndex()
        let target = try XCTUnwrap(m.items.first { $0.title.hasPrefix("Transformer") })
        m.select(target.id)
        await m.editor.select(root: root, item: m.selectedItem)
        let before = try String(contentsOf: root.appendingPathComponent(target.path), encoding: .utf8)
        XCTAssertNotNil(m.editor.base)
        m.editor.beginEdit()
        m.editor.draft?.title = "直した題"
        m.editor.draft?.tags = ["推論", "新しいタグ"]
        await m.mutate { await m.editor.save(root: m.root) }
        XCTAssertEqual(m.editor.notice, .saved)
        XCTAssertEqual(m.selectedItem?.title, "直した題", "索引が追いつくまで、一覧に変更を重ねる")
        XCTAssertEqual(m.selectedItem?.tags, ["推論", "新しいタグ"])
        let after = try String(contentsOf: root.appendingPathComponent(target.path), encoding: .utf8)
        XCTAssertTrue(after.contains("unknown_field: 知らない項目は消さずに残す"))
        XCTAssertTrue(after.contains("title: 直した題"))
        XCTAssertNotEqual(before, after)
        // 索引を作り直さないまま一覧を引き直しても、重ねた変更は残る
        m.search = "Transformer"
        m.search = ""
        XCTAssertEqual(m.items.first { $0.id == target.id }?.title, "直した題")
    }

    func testWatchToggleStaysVisibleUntilTheIndexCatchesUp() async throws {
        let tmp = try tempDir()
        let root = try fixture(into: tmp)
        let m = makeModel(env: ["TERRIER_ROOT": root.path], cache: tmp.appendingPathComponent("cache"))
        await m.reloadIndex()
        m.filter = .all
        let video = try XCTUnwrap(m.items.first { $0.isVideo && $0.watchState != "watched" })
        m.select(video.id)
        await m.editor.select(root: root, item: m.selectedItem)
        await m.mutate { await m.editor.setWatch(root: m.root, to: "watched") }
        XCTAssertEqual(m.selectedItem?.watchState, "watched")
        XCTAssertEqual(m.selectedItem?.updated, video.updated, "視聴済みだけでは updated は進まない")
        m.search = "x"
        m.search = ""      // 一覧を引き直しても、索引が古い間は重ねたまま
        XCTAssertEqual(m.items.first { $0.id == video.id }?.watchState, "watched")
    }

    func testSelectionChanges() async throws {
        let tmp = try tempDir()
        let root = try fixture(into: tmp)
        let m = makeModel(env: ["TERRIER_ROOT": root.path], cache: tmp.appendingPathComponent("cache"))
        await m.reloadIndex()
        let first = m.items[0], second = m.items[1]

        // 編集中に別の資料を選ぶ → 移らない。理由を出し、下書きは残る
        m.select(first.id)
        await m.editor.select(root: root, item: m.selectedItem)
        m.editor.beginEdit()
        m.editor.draft?.title = "途中"
        m.select(second.id)
        XCTAssertEqual(m.selection, first.id, "未保存のときは別の資料へ移らない")
        if case .failed = m.editor.notice {} else { XCTFail("理由を出す") }
        XCTAssertEqual(m.editor.draft?.title, "途中")

        // 編集中に同じ資料を選び直す → 何も起きない(下書きも消えない)
        m.select(first.id)
        XCTAssertEqual(m.selection, first.id)
        XCTAssertTrue(m.editor.isDirty)

        // 編集中に選択を外す → 外れない
        m.select(nil)
        XCTAssertEqual(m.selection, first.id)

        // 取り消せば移れる。選択を外すこともできる
        m.editor.cancelEdit()
        m.select(second.id)
        XCTAssertEqual(m.selection, second.id)
        m.select(nil)
        XCTAssertNil(m.selection)
        XCTAssertNil(m.selectedItem)
        m.select(nil)                       // 外れたまま外す
        XCTAssertNil(m.selection)

        // 束縛を通した選択も同じ道を通る
        m.selectionBinding.wrappedValue = first.id
        XCTAssertEqual(m.selection, first.id)
    }

    func testDirtyItemStaysWhenTheFilterHidesIt() async throws {
        let tmp = try tempDir()
        let root = try fixture(into: tmp)
        let m = makeModel(env: ["TERRIER_ROOT": root.path], cache: tmp.appendingPathComponent("cache"))
        await m.reloadIndex()
        let target = try XCTUnwrap(m.items.first { $0.status == "inbox" })
        m.select(target.id)
        await m.editor.select(root: root, item: m.selectedItem)
        m.editor.beginEdit()
        m.editor.draft?.title = "途中"
        m.filter = .archived                // 一覧から消える絞り込み
        XCTAssertEqual(m.selection, target.id)
        XCTAssertEqual(m.selectedItem?.id, target.id, "直している途中の資料は画面に残す")
        m.editor.cancelEdit()
        m.search = "x"                      // 一覧を引き直すと、見えない選択は外れる
        XCTAssertNil(m.selection)
    }

    func testManifestBeingRewrittenKeepsThePreviousIndex() async throws {
        let tmp = try tempDir()
        let root = try fixture(into: tmp)
        let m = makeModel(env: ["TERRIER_ROOT": root.path], cache: tmp.appendingPathComponent("cache"))
        await m.reloadIndex()
        let mf = root.appendingPathComponent("index/manifest.json")
        let good = try Data(contentsOf: mf)
        try Data("{".utf8).write(to: mf)
        await m.reloadIndex()
        XCTAssertEqual(m.items.count, 4)
        try good.write(to: mf)
        await m.reloadIndex()
        XCTAssertEqual(m.items.count, 4)
        XCTAssertNil(m.problem)
    }

    func testChoosingAnotherRootDropsThePreviousLibrary() async throws {
        let tmp = try tempDir()
        let root = try fixture(into: tmp)
        let m = makeModel(env: ["TERRIER_ROOT": root.path], cache: tmp.appendingPathComponent("cache"))
        await m.reloadIndex()
        m.select(m.items.first?.id)
        XCTAssertFalse(m.items.isEmpty)
        let empty = tmp.appendingPathComponent("empty")
        try FileManager.default.createDirectory(at: empty, withIntermediateDirectories: true)
        await m.choose(root: empty)
        XCTAssertTrue(m.items.isEmpty)
        XCTAssertNil(m.selection)
        XCTAssertEqual(m.counts, Counts())
        XCTAssertTrue(m.tree.isEmpty)
        XCTAssertNil(m.manifest)
    }

    func testRebuiltIndexWithSameGenerationIsReloaded() async throws {
        let tmp = try tempDir()
        let root = try fixture(into: tmp)
        let m = makeModel(env: ["TERRIER_ROOT": root.path], cache: tmp.appendingPathComponent("cache"))
        await m.reloadIndex()
        XCTAssertEqual(m.counts.all, 6)
        // 別の中身の索引に差し替える(世代は同じ 1 のまま)
        let other = try tempDir()
        let src2 = try fixture(into: other)
        try FileManager.default.removeItem(at: src2.appendingPathComponent("items/clip/2026/12"))
        let out = Process()
        out.executableURL = URL(fileURLWithPath: "/usr/bin/sqlite3")
        out.arguments = [src2.appendingPathComponent("index/library.sqlite").path, "DELETE FROM items WHERE type='note'; DELETE FROM items_fts;"]
        try out.run(); out.waitUntilExit()
        let data = try Data(contentsOf: src2.appendingPathComponent("index/library.sqlite"))
        try data.write(to: root.appendingPathComponent("index/library.sqlite"))
        var mf = try String(contentsOf: root.appendingPathComponent("index/manifest.json"), encoding: .utf8)
        let old = try Manifest.read(from: root.appendingPathComponent("index/manifest.json")).files["library.sqlite"]!
        let sum = Self.sha256(data)
        mf = mf.replacingOccurrences(of: old.sha256, with: sum).replacingOccurrences(of: "\"bytes\": \(old.bytes)", with: "\"bytes\": \(data.count)")
        try mf.write(to: root.appendingPathComponent("index/manifest.json"), atomically: true, encoding: .utf8)
        await m.reloadIndex()
        XCTAssertEqual(m.counts.all, 5, "世代が同じでも、中身が変われば読み直す")
    }

    static func sha256(_ d: Data) -> String {
        let p = Process()
        p.executableURL = URL(fileURLWithPath: "/usr/bin/shasum")
        p.arguments = ["-a", "256"]
        let inPipe = Pipe(), outPipe = Pipe()
        p.standardInput = inPipe; p.standardOutput = outPipe
        try? p.run()
        inPipe.fileHandleForWriting.write(d)
        try? inPipe.fileHandleForWriting.close()
        let s = String(decoding: outPipe.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
        return String(s.split(separator: " ")[0])
    }
}
