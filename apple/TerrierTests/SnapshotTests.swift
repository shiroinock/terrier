import AppKit
import SwiftUI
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

    func render(_ view: some View, size: CGSize, name: String, dark: Bool = false) throws {
        guard let dir = ProcessInfo.processInfo.environment["TERRIER_SNAPSHOT_DIR"] else { return }
        let host = NSHostingView(rootView: view.frame(width: size.width, height: size.height))
        host.frame = CGRect(origin: .zero, size: size)
        let win = NSWindow(contentRect: host.frame, styleMask: [.titled], backing: .buffered, defer: false)
        win.appearance = NSAppearance(named: dark ? .darkAqua : .aqua)
        win.contentView = host
        host.layoutSubtreeIfNeeded()
        RunLoop.current.run(until: Date().addingTimeInterval(0.8))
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
}
