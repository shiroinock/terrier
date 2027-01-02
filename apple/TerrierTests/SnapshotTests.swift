import AppKit
import SwiftUI
import TerrierKit
import XCTest
@testable import Terrier

/// 画面の書き出し(画面収録の権限を使わず、アプリ自身が描く)。
/// TEST_RUNNER_TERRIER_SNAPSHOT_DIR を指定したときだけ PNG を書く。置き場は一時フォルダに写した見本。
@MainActor
final class SnapshotTests: XCTestCase {
    func fixtureRoot() throws -> URL {
        let src = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent().deletingLastPathComponent()
            .appendingPathComponent("TerrierKit/Tests/TerrierKitTests/Fixtures/library")
        let tmp = FileManager.default.temporaryDirectory.appendingPathComponent("terrier-snap-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: tmp, withIntermediateDirectories: true)
        let dst = tmp.appendingPathComponent("library")
        try FileManager.default.copyItem(at: src, to: dst)
        addTeardownBlock { try? FileManager.default.removeItem(at: tmp) }
        return dst
    }

    /// 画像の読み込みのような、画面が始める非同期の仕事が終わるのを待ってから書き出す
    /// (`RunLoop` を回して待つと、メインの上の仕事が進まない)
    func renderLoaded(_ view: some View, size: CGSize, name: String, dark: Bool = false) async throws {
        let win = window(view, size: size, dark: dark)
        for _ in 0..<8 { win.contentView?.layoutSubtreeIfNeeded(); try await Task.sleep(for: .milliseconds(100)) }
        try write(win, name: name)
    }

    func render(_ view: some View, size: CGSize, name: String, dark: Bool = false) throws {
        guard ProcessInfo.processInfo.environment["TERRIER_SNAPSHOT_DIR"] != nil else { return }
        let win = window(view, size: size, dark: dark)
        RunLoop.current.run(until: Date().addingTimeInterval(0.8))
        try write(win, name: name)
    }

    private func window(_ view: some View, size: CGSize, dark: Bool) -> NSWindow {
        let host = NSHostingView(rootView: view.frame(width: size.width, height: size.height))
        host.frame = CGRect(origin: .zero, size: size)
        let win = NSWindow(contentRect: host.frame, styleMask: [.titled], backing: .buffered, defer: false)
        win.appearance = NSAppearance(named: dark ? .darkAqua : .aqua)
        win.contentView = host
        host.layoutSubtreeIfNeeded()
        return win
    }

    private func write(_ win: NSWindow, name: String) throws {
        guard let dir = ProcessInfo.processInfo.environment["TERRIER_SNAPSHOT_DIR"] else { return }
        let host = try XCTUnwrap(win.contentView)
        host.layoutSubtreeIfNeeded()
        let rep = try XCTUnwrap(host.bitmapImageRepForCachingDisplay(in: host.bounds))
        host.cacheDisplay(in: host.bounds, to: rep)
        let png = try XCTUnwrap(rep.representation(using: .png, properties: [:]))
        try png.write(to: URL(fileURLWithPath: dir).appendingPathComponent(name))
    }

    func testRenderLibrary() async throws {
        let root = try fixtureRoot()
        let d = UserDefaults(suiteName: "terrier-snap-\(UUID().uuidString)")!
        let m = LibraryModel(cacheDir: root.deletingLastPathComponent().appendingPathComponent("cache"), defaults: d,
                             env: ["TERRIER_ROOT": root.path], configFile: nil)
        await m.reloadIndex()
        XCTAssertNotNil(m.manifest)
        XCTAssertEqual(m.items.count, 4)
        m.select(m.items.first?.id)
        await m.editor.select(root: root, item: m.selectedItem)
        // NavigationSplitView は画面の外へ描くとサイドバーが空になるので、同じ 3 つの部品を並べて書き出す
        func window(_ m: LibraryModel) -> some View {
            HStack(spacing: 0) {
                SidebarView(model: m).frame(width: 232)
                ItemListView(model: m).frame(width: 380)
                Divider()
                DetailView(model: m).frame(maxWidth: .infinity)
            }
            .background(Lievre.bg)
        }
        try render(window(m), size: CGSize(width: 1180, height: 640), name: "mac-library-light.png")
        try render(window(m), size: CGSize(width: 1180, height: 640), name: "mac-library-dark.png", dark: true)
        m.search = "推論"
        XCTAssertEqual(m.items.count, 1)
        m.select(m.items.first?.id)
        await m.editor.select(root: root, item: m.selectedItem)
        XCTAssertNotNil(m.editor.base, "本文を読めている")
        try render(window(m), size: CGSize(width: 1180, height: 640), name: "mac-library-search-light.png")
        // 閲覧の画面(本文の Markdown を表示)
        try render(window(m), size: CGSize(width: 1180, height: 760), name: "mac-view-light.png")
        // 編集の画面
        m.editor.beginEdit()
        try render(window(m), size: CGSize(width: 1180, height: 760), name: "mac-edit-light.png")
        try render(window(m), size: CGSize(width: 1180, height: 760), name: "mac-edit-dark.png", dark: true)
    }

    /// 置き場が決まっていない画面(明暗)
    func testRenderNoRoot() throws {
        let d = UserDefaults(suiteName: "terrier-snap-\(UUID().uuidString)")!
        let m = LibraryModel(cacheDir: FileManager.default.temporaryDirectory.appendingPathComponent("terrier-snap-cache-\(UUID().uuidString)"),
                             defaults: d, env: [:], configFile: nil)
        XCTAssertNil(m.root)
        let v = RootView(model: m)
        try render(v, size: CGSize(width: 900, height: 560), name: "mac-noroot-light.png")
        try render(v, size: CGSize(width: 900, height: 560), name: "mac-noroot-dark.png", dark: true)
    }

    /// 衝突と取り込みの状況の画面(見本の置き場に、同じ id のファイル・混ぜられなかった版・取り込みの結果・受付箱の失敗を足して描く)
    func testRenderStatusScreens() async throws {
        let root = try fixtureRoot()
        let fm = FileManager.default
        func put(_ rel: String, _ text: String) throws {
            let u = root.appendingPathComponent(rel)
            try fm.createDirectory(at: u.deletingLastPathComponent(), withIntermediateDirectories: true)
            try text.write(to: u, atomically: true, encoding: .utf8)
        }
        let doc = { (id: String, title: String, tags: String, updated: String, body: String) in
            "---\nid: \(id)\ntype: note\ntitle: \(title)\nstatus: inbox\ntags: [\(tags)]\ncreated: 2026-12-01T09:00:00+09:00\nupdated: \(updated)\n---\n\(body)\n"
        }
        try put("items/note/2026/12/01jeq9dup00000000000000001-読書メモ.md",
                doc("01jeq9dup00000000000000001", "読書メモ", "本, 読書", "2026-12-08T10:00:00+09:00", "# 読書メモ\n\n第 3 章まで読んだ。\n- 注意の話\n- 記憶の話"))
        try put("items/note/2026/12/01jeq9dup00000000000000001-読書メモ 2.md",
                doc("01jeq9dup00000000000000001", "読書メモ", "本", "2026-12-09T08:30:00+09:00", "# 読書メモ\n\n第 4 章まで読んだ。\n- 注意の話\n- 習慣の話"))
        try put("items/note/2026/12/01jeq8cpy00000000000000002-買い物の覚え書き.md",
                doc("01jeq8cpy00000000000000002", "買い物の覚え書き", "生活", "2026-12-09T07:00:00+09:00", "牛乳\n卵\nコーヒー豆"))
        try put("conflicts/01jeq8cpy00000000000000002-20261209T071500Z-MacBook.md",
                doc("01jeq8cpy00000000000000002", "買い物の覚え書き", "生活", "2026-12-09T06:50:00+09:00", "牛乳\n卵\n食パン"))
        try put("inbox/20261209-aaa.json", "{}")
        try put("inbox/20261209-bbb.json", "{}")
        try put("inbox/failed/broken-share.json", "x")
        // 取り込みの結果(manifest の ingest ブロック)
        let mf = root.appendingPathComponent("index/manifest.json")
        var obj = try XCTUnwrap(JSONSerialization.jsonObject(with: Data(contentsOf: mf)) as? [String: Any])
        obj["ingest"] = ["last_run": "2026-12-09T08:50:00+09:00", "created": 3, "merged": 1, "inbox_failed": 1,
                         "captured": 2, "capture_failed_this_run": 1, "capture_failed_total": 1]
        obj["x"] = ["connected": true, "last_success": "2026-12-08T21:20:00+09:00", "consecutive_failures": 2,
                    "last_failure": "seen_dataless", "last_failure_at": "2026-12-09T09:20:00+09:00"]
        try JSONSerialization.data(withJSONObject: obj, options: [.prettyPrinted, .sortedKeys]).write(to: mf)

        let d = UserDefaults(suiteName: "terrier-snap-\(UUID().uuidString)")!
        let m = LibraryModel(cacheDir: root.deletingLastPathComponent().appendingPathComponent("cache"), defaults: d,
                             env: ["TERRIER_ROOT": root.path], configFile: nil)
        await m.reloadIndex()
        XCTAssertNotNil(m.manifest?.ingest)
        m.show(.conflicts)
        // 索引の読み込みと画面の切り替えが始めた読み直しが終わってから、試験用の行を入れる(後から上書きされないように)
        await m.statusRefresh?.value
        // 索引に衝突の行は無いので、同じ id の行は画面の状態に直接入れる(CLI の索引が作る行と同じ形)
        let dup = ConflictRow(itemID: "01jeq9dup00000000000000001", kind: "duplicate-id",
                              paths: "items/note/2026/12/01jeq9dup00000000000000001-読書メモ.md\nitems/note/2026/12/01jeq9dup00000000000000001-読書メモ 2.md",
                              detail: "同じ id のファイルが複数ある")
        let failed = try XCTUnwrap(m.items.first { $0.captureState == "failed" })
        await m.status.reload(root: root, rows: [dup], failed: [failed],
                              mainPaths: ["01jeq8cpy00000000000000002": "items/note/2026/12/01jeq8cpy00000000000000002-買い物の覚え書き.md"])
        func window(_ screen: some View) -> some View {
            HStack(spacing: 0) {
                SidebarView(model: m).frame(width: 232)
                screen.frame(maxWidth: .infinity)
            }
            .background(Lievre.bg)
        }
        let size = CGSize(width: 1180, height: 640)
        await m.status.select(.row(dup.id), root: root)
        XCTAssertEqual(m.status.sides.count, 2)
        try render(window(ConflictsView(model: m)), size: size, name: "mac-conflicts-duplicate-light.png")
        try render(window(ConflictsView(model: m)), size: size, name: "mac-conflicts-duplicate-dark.png", dark: true)
        let copy = try XCTUnwrap(m.status.copies.first)
        await m.status.select(.copy(copy.path), root: root)
        XCTAssertEqual(m.status.sides.map(\.label), ["手元の版", "相手の版"])
        try render(window(ConflictsView(model: m)), size: size, name: "mac-conflicts-copy-light.png")
        m.show(.ingest)
        await m.statusRefresh?.value
        try render(window(IngestView(model: m)), size: CGSize(width: 1180, height: 820), name: "mac-ingest-light.png")
        try render(window(IngestView(model: m)), size: CGSize(width: 1180, height: 820), name: "mac-ingest-dark.png", dark: true)

        let pdfs = try ["風の観測記録", "海辺の植物図鑑"].enumerated().map { n, title in
            let id = "01hx2kq8w3e5r7t9y1v3j5m7p" + String(n)
            let item = Item(id: id, path: "items/clip/\(id).md", type: "clip", title: title,
                            url: "https://example.invalid/paper/\(n)", captureState: "failed")
            try put(item.path, "---\nid: \(id)\ntype: clip\ncapture:\n  state: failed\n  error: HTML ではない(application/pdf)\n  attempts: 4\n---\n")
            return item
        }
        m.status.refresh = {
            await m.status.reload(root: root, rows: [], failed: pdfs, mainPaths: [:])
        }
        await m.status.refresh?()
        XCTAssertEqual(m.status.failures.filter { $0.canRetryPDF }.count, 2)
        try render(window(IngestView(model: m)), size: CGSize(width: 1180, height: 1080), name: "mac-pdf-retry.png")
        let first = try XCTUnwrap(m.status.failures.first)
        await m.status.requestPDFs([first], root: root)
        XCTAssertEqual(m.status.failures.map(\.pdfRetryPending), [true, false])
        await m.status.requestPDFs(m.status.failures, root: root)
        XCTAssertEqual(m.status.failures.map(\.pdfRetryPending), [true, true])
        try render(window(IngestView(model: m)), size: CGSize(width: 1180, height: 1080), name: "mac-pdf-requested.png")
        m.status.refresh = nil
    }
}
