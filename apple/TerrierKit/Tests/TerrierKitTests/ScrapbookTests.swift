import Foundation
import SQLite3
import XCTest
@testable import TerrierKit

final class ScrapbookTests: XCTestCase {
    var tmp: URL!

    override func setUpWithError() throws {
        tmp = FileManager.default.temporaryDirectory.appendingPathComponent("terrier-scrap-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: tmp, withIntermediateDirectories: true)
    }

    override func tearDownWithError() throws { try? FileManager.default.removeItem(at: tmp) }

    // MARK: 作る

    func testCreateWritesACollectionFile() throws {
        let now = Date(timeIntervalSince1970: 1_798_520_400)
        let c = try ScrapbookStore.create(root: tmp, title: "  UI の\n参考: 画面/部品 ", now: now)
        XCTAssertEqual(c.title, "UI の 参考: 画面/部品")
        XCTAssertEqual(c.kind, "scrapbook")
        XCTAssertEqual(c.path, "collections/\(c.id)-UI-の-参考-画面-部品.md")
        XCTAssertNotNil(c.id.range(of: "^[0-9a-hjkmnp-tv-z]{26}$", options: .regularExpression))
        let f = try XCTUnwrap(MarkdownFile(parsing: String(contentsOf: tmp.appendingPathComponent(c.path), encoding: .utf8)))
        XCTAssertEqual(f.scalar("id"), c.id)
        XCTAssertEqual(f.scalar("type"), "collection")
        XCTAssertEqual(f.scalar("title"), c.title)
        XCTAssertEqual(f.scalar("kind"), "scrapbook")
        XCTAssertEqual(f.scalar("created"), ItemStore.iso(now))
    }

    func testCreateRefusesEmptyAndSameTitle() throws {
        XCTAssertThrowsError(try ScrapbookStore.create(root: tmp, title: " \n\u{8}")) { XCTAssertEqual($0 as? ScrapbookError, .emptyTitle) }
        XCTAssertFalse(FileManager.default.fileExists(atPath: tmp.appendingPathComponent("collections").path), "何も書かない")
        // 索引が追いつく前でも、作ったばかりの題と、濁点を分けて書いた同じ題は断る
        _ = try ScrapbookStore.create(root: tmp, title: "がぞう")
        for t in ["がぞう", "か\u{3099}ぞう", " がぞう "] {
            XCTAssertThrowsError(try ScrapbookStore.create(root: tmp, title: t)) { XCTAssertEqual($0 as? ScrapbookError, .duplicateTitle("がぞう")) }
        }
        XCTAssertEqual(try FileManager.default.contentsOfDirectory(atPath: tmp.appendingPathComponent("collections").path).count, 1)
    }

    func testControlCharactersAreDropped() throws {
        XCTAssertEqual(try ScrapbookStore.create(root: tmp, title: "UI\u{8}参考\u{7f}\tメモ").title, "UI参考 メモ")
    }

    func testMissingRootIsNotMadeAgain() {
        let gone = tmp.appendingPathComponent("動かした置き場")
        XCTAssertThrowsError(try ScrapbookStore.create(root: gone, title: "x")) { XCTAssertEqual($0 as? ScrapbookError, .noRoot) }
        XCTAssertFalse(FileManager.default.fileExists(atPath: gone.path))
    }

    func testTitleCannotLeaveTheFolder() throws {
        let c = try ScrapbookStore.create(root: tmp, title: "../../外")
        XCTAssertTrue(FileManager.default.fileExists(atPath: tmp.appendingPathComponent(c.path).path))
        XCTAssertEqual(c.path.filter { $0 == "/" }.count, 1)
    }

    func testULIDTimePartMatchesTheCLI() {
        // 時刻の部分は CLI と同じ(作った時刻の順に並ぶ)。x.5 ミリ秒の丸めを避けて、0.25 秒の倍数で見る
        XCTAssertEqual(ULID.make(Date(timeIntervalSince1970: 1469918176.25)).prefix(10), "01aryz6rzt")
        XCTAssertLessThan(ULID.make(Date(timeIntervalSince1970: 1000)).prefix(10), ULID.make(Date(timeIntervalSince1970: 2000)).prefix(10))
        XCTAssertNotEqual(ULID.make(Date(timeIntervalSince1970: 1)), ULID.make(Date(timeIntervalSince1970: 1)))
    }

    // MARK: 並びと中身

    /// 作り物の索引(CLI の表のうち、読むところだけ)
    private func index(_ rows: [(id: String, url: String, site: String, created: String)], collections: [(String, String)] = [], extra: String = "") throws -> LibraryIndex {
        let path = tmp.appendingPathComponent("ix.sqlite").path
        var db: OpaquePointer?
        XCTAssertEqual(sqlite3_open(path, &db), SQLITE_OK)
        defer { sqlite3_close(db) }
        var sql = """
        CREATE TABLE items (id TEXT PRIMARY KEY, path TEXT, type TEXT, title TEXT, url TEXT, site TEXT, status TEXT, created TEXT, updated TEXT,
          published TEXT, thumbnail TEXT, excerpt TEXT, capture_state TEXT, watch_state TEXT, video_id TEXT, channel_name TEXT, duration INTEGER, shorts INTEGER);
        CREATE TABLE item_collections (item_id TEXT, collection_id TEXT);
        CREATE TABLE item_tags (item_id TEXT, tag TEXT);
        BEGIN;
        """
        for r in rows {
            sql += "INSERT INTO items(id,path,type,title,url,site,status,created) VALUES('\(r.id)','p','clip','題 \(r.id)','\(r.url)','\(r.site)','inbox','\(r.created)');"
        }
        for c in collections { sql += "INSERT INTO item_collections VALUES('\(c.0)','\(c.1)');" }
        XCTAssertEqual(sqlite3_exec(db, sql + extra + "COMMIT;", nil, nil, nil), SQLITE_OK, String(cString: sqlite3_errmsg(db)))
        let m = try JSONDecoder().decode(Manifest.self, from: Data(contentsOf: XCTUnwrap(Bundle.module.url(forResource: "library", withExtension: nil)).appendingPathComponent("index/manifest.json")))
        return try LibraryIndex(path: path, manifest: m)
    }

    func testXPostsAreThePostsOnly() throws {
        let ix = try index([
            ("a", "https://x.com/someone/status/1", "x.com", "2026-12-01T09:00:00+09:00"),
            ("b", "https://twitter.com/someone/status/2", "twitter.com", "2026-12-03T09:00:00+09:00"),
            ("c", "https://x.com/someone", "x.com", "2026-12-04T09:00:00+09:00"),
            ("e", "https://x.com/i/web/statuses/5?s=20", "x.com", "2026-12-02T09:00:00+09:00"),
            ("f", "https://x.com/intent/tweet?url=https://x.com/a/status/6", "x.com", "2026-12-04T10:00:00+09:00"),
            ("d", "https://example.com/status/3", "example.com", "2026-12-05T09:00:00+09:00"),
        ])
        XCTAssertEqual(try ix.itemIDs(filter: .xPosts), ["b", "e", "a"])
        XCTAssertEqual(try ix.items(filter: .xPosts).map(\.id), ["b", "e", "a"])
    }

    func testIDsKeepTheOrderAndItemsFollowTheIDs() throws {
        // 時差の違う日時も、実際の時刻の順に並ぶ
        let ix = try index([
            ("a", "u", "s", "2026-12-01T09:00:00+09:00"), ("b", "u", "s", "2026-12-01T01:00:00Z"), ("c", "u", "s", "2026-12-01T08:00:00+09:00"),
        ], collections: [("a", "k1"), ("a", "k2"), ("c", "k1")])
        XCTAssertEqual(try ix.itemIDs(filter: .all), ["b", "a", "c"])
        XCTAssertEqual(try ix.itemIDs(filter: .collection("k1")), ["a", "c"])
        XCTAssertEqual(try ix.items(ids: ["c", "無い", "b"]).map(\.id), ["c", "b"])
        XCTAssertEqual(try ix.items(ids: []), [])
        XCTAssertEqual(try ix.collectionIDs(itemIDs: ["a", "b", "c"]), ["a": ["k1", "k2"], "c": ["k1"]])
    }

    func testTheIndexCanBeReadFromManyThreadsAtOnce() throws {
        let ix = try index((0..<200).map { ("i\($0)", "u", "s", "2026-12-01T09:00:00+09:00") })
        let ids = try ix.itemIDs(filter: .all)
        DispatchQueue.concurrentPerform(iterations: 200) { _ in XCTAssertEqual((try? ix.items(ids: ids))?.count, 200) }
    }

    func testCards() throws {
        XCTAssertFalse(try index([]).hasCards(), "古い CLI の索引")
        try FileManager.default.removeItem(at: tmp.appendingPathComponent("ix.sqlite"))
        let ix = try index([], extra: """
            CREATE TABLE cards (item_id TEXT PRIMARY KEY, text TEXT, images TEXT, quote_author TEXT, quote_text TEXT) WITHOUT ROWID;
            INSERT INTO cards VALUES('a','文','["https://pbs.twimg.com/media/a.jpg","https://pbs.twimg.com/media/b.jpg"]','見本 (@m)','元');
            INSERT INTO cards VALUES('b','文だけ','[]',NULL,NULL);
            """)
        XCTAssertTrue(ix.hasCards())
        let c = try ix.cards(ids: ["a", "b", "無い"])
        XCTAssertEqual(c.count, 2)
        XCTAssertEqual(c["a"]?.images.map(\.lastPathComponent), ["a.jpg", "b.jpg"])
        XCTAssertEqual(c["a"]?.quoteAuthor, "見本 (@m)")
        XCTAssertEqual(c["b"], PostCard(text: "文だけ"))
        XCTAssertEqual(try ix.cardImages().keys.sorted(), ["a"])
    }
}
