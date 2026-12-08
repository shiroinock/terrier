import Foundation
import XCTest
@testable import TerrierKit

/// 試験の置き場は一時フォルダに写したもの(本物の iCloud にも、リポジトリの中にも書かない)。
final class LibraryIndexTests: XCTestCase {
    var tmp: URL!
    var root: URL!

    override func setUpWithError() throws {
        tmp = FileManager.default.temporaryDirectory.appendingPathComponent("terrier-test-\(UUID().uuidString)")
        let src = try XCTUnwrap(Bundle.module.url(forResource: "library", withExtension: nil))
        root = tmp.appendingPathComponent("library")
        try FileManager.default.createDirectory(at: tmp, withIntermediateDirectories: true)
        try FileManager.default.copyItem(at: src, to: root)
    }

    override func tearDownWithError() throws {
        try? FileManager.default.removeItem(at: tmp)
    }

    func load() throws -> LibraryIndex {
        try IndexLoader.load(root: root, cacheDir: tmp.appendingPathComponent("cache"))
    }

    func testCountsAndFilters() throws {
        let ix = try load()
        let c = try ix.counts()
        XCTAssertEqual(c.all, 6)
        XCTAssertEqual(c.archived, 2)
        XCTAssertEqual(c.inbox, 4)
        XCTAssertEqual(c.unwatched, 1)
        XCTAssertEqual(c.watched, 1)
        XCTAssertEqual(c.captureFailed, 1)
        XCTAssertEqual(try ix.items(filter: .archived).map(\.title).sorted(), ["アーカイブ済みの記事", "打ち合わせメモ"].sorted())
        XCTAssertEqual(try ix.items(filter: .watched).map(\.title), ["視聴済みの動画"])
        XCTAssertEqual(try ix.items(filter: .unwatched).map(\.title), ["某動画"])
        // 新しい順
        let all = try ix.items(filter: .all)
        XCTAssertEqual(all.map(\.created), all.map(\.created).sorted(by: >))
        XCTAssertEqual(all.first?.title, "取り込みに失敗した記事")
    }

    func testCollectionsAndTags() throws {
        let ix = try load()
        let ml = "01hx2kq8w3e5r7t9y1v3j5m7pa"
        XCTAssertEqual(Set(try ix.items(filter: .collection(ml)).map(\.title)), ["Transformer の推論を速くする 5 つの方法", "某動画"])
        let rust = try ix.items(filter: .tag("rust"))
        XCTAssertEqual(rust.map(\.title), ["アーカイブ済みの記事"])
        XCTAssertEqual(rust.first?.tags, ["rust"])
        let tree = try ix.collectionTree()
        XCTAssertEqual(tree.map(\.collection.title), ["機械学習"])
        XCTAssertEqual(tree.first?.children?.map(\.collection.title), ["深層学習"])
    }

    func testSearch() throws {
        let ix = try load()
        // 3 字以上: 全文索引(題・URL・タグ・抜粋)
        XCTAssertEqual(try ix.items(filter: .all, search: "推論を速く").map(\.title), ["Transformer の推論を速くする 5 つの方法"])
        // 2 字以下: LIKE(題・URL・タグ)
        XCTAssertTrue(try ix.items(filter: .all, search: "推論").map(\.title).contains("Transformer の推論を速くする 5 つの方法"))
        XCTAssertEqual(try ix.items(filter: .all, search: "動画").map(\.title).sorted(), ["某動画", "視聴済みの動画"].sorted())
        // 絞り込みと組み合わせる
        XCTAssertEqual(try ix.items(filter: .archived, search: "動画").count, 0)
        // 引用符・% を含んでも落ちない
        XCTAssertNoThrow(try ix.items(filter: .all, search: "\"abc\" OR *"))
        XCTAssertEqual(try ix.items(filter: .all, search: "%").count, 0)
        XCTAssertEqual(try ix.items(filter: .all, search: "存在しない語です").count, 0)
    }

    func testTreeSurvivesCyclesAndMissingParents() {
        func row(_ id: String, _ parents: [String]) -> CollectionRow {
            CollectionRow(id: id, path: "", title: id, kind: "normal", order: 0, parents: parents, excerpt: "")
        }
        // a と b が互いを親にしている(壊れたデータ)。ルートが無くても落ちない
        XCTAssertEqual(LibraryIndex.tree(from: [row("a", ["b"]), row("b", ["a"])]).count, 0)
        // 親が見つからないものはルート。複数の親の下に出る
        let t = LibraryIndex.tree(from: [row("p", []), row("q", []), row("c", ["p", "q"]), row("o", ["ghost"])])
        XCTAssertEqual(Set(t.map(\.collection.id)), ["p", "q", "o"])
        XCTAssertEqual(t.first { $0.collection.id == "q" }?.children?.first?.id, "q/c")
    }

    func testLoaderRefusesHalfSyncedIndex() throws {
        _ = try load()
        let lib = root.appendingPathComponent("index/library.sqlite")
        try Data("途中まで同期された".utf8).write(to: lib)
        XCTAssertThrowsError(try IndexLoader.load(root: root, cacheDir: tmp.appendingPathComponent("cache2"))) { err in
            guard case IndexError.notReady = err else { return XCTFail("\(err)") }
        }
        try FileManager.default.removeItem(at: root.appendingPathComponent("index/manifest.json"))
        XCTAssertThrowsError(try IndexLoader.load(root: root, cacheDir: tmp.appendingPathComponent("cache3"))) { err in
            guard case IndexError.noManifest = err else { return XCTFail("\(err)") }
        }
    }

    func testManifestIngestBlock() throws {
        let json = #"{"version":1,"generation":3,"built_at":"x","counts":{},"files":{},"ingest":{"last_run":"2026-12-07T10:00:00+09:00","created":2,"merged":1,"inbox_failed":1,"captured":2,"capture_failed_this_run":0,"capture_failed_total":4}}"#
        let m = try JSONDecoder().decode(Manifest.self, from: Data(json.utf8))
        XCTAssertEqual(m.ingest?.captureFailedTotal, 4)
        XCTAssertEqual(m.ingest?.inboxFailed, 1)
    }

    func testRootResolver() throws {
        let cfg = tmp.appendingPathComponent("config.toml")
        try "# コメント\nroot = \"~/lib\"  # 後ろのコメント\n[other]\nroot = \"/no\"\n".write(to: cfg, atomically: true, encoding: .utf8)
        let home = NSHomeDirectory()
        XCTAssertEqual(RootResolver.resolve(env: ["TERRIER_ROOT": "/opt/x"], configFile: cfg, saved: "/s")?.path, "/opt/x")
        XCTAssertEqual(RootResolver.resolve(env: [:], configFile: cfg, saved: "/s")?.path, home + "/lib")
        XCTAssertEqual(RootResolver.resolve(env: [:], configFile: nil, saved: "/s")?.path, "/s")
        XCTAssertNil(RootResolver.resolve(env: [:], configFile: nil, saved: nil), "既定の置き場は無い")
        XCTAssertEqual(RootResolver.defaultConfigFile(env: ["XDG_CONFIG_HOME": "/c"], home: URL(fileURLWithPath: "/h")).path, "/c/terrier/config.toml")
        XCTAssertEqual(RootResolver.defaultConfigFile(env: [:], home: URL(fileURLWithPath: "/h")).path, "/h/.config/terrier/config.toml")
    }
}

final class DateTextTests: XCTestCase {
    func testShort() {
        var cal = Calendar(identifier: .gregorian)
        cal.timeZone = TimeZone(identifier: "Asia/Tokyo")!
        let now = DateText.parse("2026-12-07T12:00:00+09:00")!
        XCTAssertEqual(DateText.short("2026-12-07T09:12:33+09:00", now: now, calendar: cal), "9:12")
        XCTAssertEqual(DateText.short("2026-11-20T09:00:00+09:00", now: now, calendar: cal), "11月20日")
        XCTAssertEqual(DateText.short("2025-01-02T09:00:00+09:00", now: now, calendar: cal), "2025年1月2日")
        XCTAssertEqual(DateText.short("壊れた", now: now, calendar: cal), "壊れた")
        XCTAssertEqual(DateText.duration(512), "8:32")
        XCTAssertEqual(DateText.duration(3723), "1:02:03")
    }
}
