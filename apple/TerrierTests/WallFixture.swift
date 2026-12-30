import AppKit
import CryptoKit
import Foundation
import SQLite3
import SwiftUI
import XCTest
@testable import Terrier
@testable import TerrierKit

/// どこへも通信させない(取りに行ったら失敗にする)
final class NoNetwork: URLProtocol {
    nonisolated(unsafe) static var asked = 0
    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func startLoading() { Self.asked += 1; client?.urlProtocol(self, didFailWithError: URLError(.notConnectedToInternet)) }
    override func stopLoading() {}
}

/// 作り物の置き場。投稿・名前・画像は、すべてここで作る
@MainActor
struct WallFixture {
    struct Post {
        var name = "見本 はなこ", handle = "mihon", text = "", images: [(CGFloat, CGFloat, NSColor)] = [], quote: (String, String)?
    }

    let tmp: URL
    let root: URL
    let model: LibraryModel
    nonisolated static let ui = "01hx2kq8w3e5r7t9y1v3j5m7sa", tool = "01hx2kq8w3e5r7t9y1v3j5m7sb"

    static func id(_ i: Int) -> String { "01jfa2n4w8k3m5q7r9s1" + String(format: "%06d", i) }
    static func imageURL(_ i: Int, _ n: Int) -> URL { URL(string: "https://pbs.twimg.com/media/fake-\(i)-\(n).jpg")! }

    nonisolated static func sample() -> [Post] {
        let blue = NSColor(hex: 0x5b7fe0), red = NSColor(hex: 0xe8553a), green = NSColor(hex: 0x3fae8c), sand = NSColor(hex: 0xe4c48a), night = NSColor(hex: 0x23264f)
        return [
            Post(name: "架空の設計室", handle: "kakuu_studio", text: "業務用の管理画面を作り直した。左の面を濃くして、数字だけを大きく。", images: [(1350, 1000, blue)]),
            Post(text: "字の太さを 1 段上げるより、余白を 4pt 足すほうが効くことが多い。"),
            Post(name: "紙とインク", handle: "paper_ink_x", text: "今月のポスター。", images: [(720, 1000, red)]),
            Post(name: "鍵盤工房", handle: "keeb_mihon", text: "冬の配色。差し色は 3 つまで、と決めてから楽になった。", images: [(900, 600, night), (900, 600, red), (900, 600, sand)]),
            Post(name: "例の開発者", handle: "rei_dev", text: "これは良い整理。うちでも同じ順番で直して、問い合わせが減った。",
                 quote: ("架空の設計室 (@kakuu_studio)", "設定画面は「よく変える」「たまに変える」「一度だけ」の 3 つに分けると、迷わなくなる。")),
            Post(name: "長文の人", handle: "nagai", text: (1...9).map { "\($0). 小さな道具を使い続けて分かったことを、ひとつずつ書いていく長い文。" }.joined(separator: "\n")),
            Post(name: "散歩と写真", handle: "sanpo", text: "朝の稜線。色が 4 層に分かれて見えた。", images: [(1500, 1000, sand)]),
            Post(name: "端末ぐらし", handle: "tty", text: "差分を読むための小さな道具を書いた。", images: [(1250, 1000, night)]),
            Post(name: "手描きの下書き", handle: "shitagaki", text: "まず紙で描く。", images: [(1000, 800, sand), (1000, 800, green)]),
            Post(name: "四つ切り", handle: "yottsu", text: "", images: [(800, 800, red), (800, 800, blue), (800, 800, green), (800, 800, sand)]),
            Post(text: "「戻る」がいつも同じ場所にあるだけで、安心して奥まで進める。"),
            Post(name: "窓辺の静物", handle: "madobe", text: "壁の色を机に少し移すと、まとまる。", images: [(850, 1000, green)]),
        ]
    }

    init(_ test: XCTestCase, posts: [Post] = WallFixture.sample(), pasted: [Int: [String]] = [0: [WallFixture.ui]], cards: Bool = true, pictures: Bool = true) throws {
        tmp = FileManager.default.temporaryDirectory.appendingPathComponent("terrier-wall-\(UUID().uuidString)")
        root = tmp.appendingPathComponent("library")
        let dir = tmp
        test.addTeardownBlock { try? FileManager.default.removeItem(at: dir) }
        let images = tmp.appendingPathComponent("images")
        let c = PictureStore.configuration()
        c.protocolClasses = [NoNetwork.self]
        for d in ["items", "collections", "index"] { try FileManager.default.createDirectory(at: root.appendingPathComponent(d), withIntermediateDirectories: true) }
        for (i, p) in posts.enumerated() {
            for (n, im) in p.images.enumerated() where pictures {
                let u = Self.imageURL(i, n), f = images.appendingPathComponent(Self.id(i))
                try FileManager.default.createDirectory(at: f, withIntermediateDirectories: true)
                try Self.picture(im.0, im.1, im.2, "\(i + 1)").write(to: f.appendingPathComponent("\(PictureStore.mark(u))-\(Int(im.0))x\(Int(im.1)).jpg"))
            }
        }
        model = LibraryModel(cacheDir: tmp.appendingPathComponent("cache"), defaults: UserDefaults(suiteName: "terrier-wall-\(UUID().uuidString)")!,
                             env: ["TERRIER_ROOT": root.path], configFile: nil,
                             pictures: PictureStore(dir: images, session: URLSession(configuration: c)),
                             stateDir: tmp.appendingPathComponent("state/terrier"))
        // どの試験も、本物の garenne は開かない
        model.wall.openGarenne = { _ in XCTFail("garenne を開こうとした"); return nil }
        for i in posts.indices { try writeItem(i, posts[i], books: pasted[i] ?? []) }
        try publish(posts, pasted: pasted, cards: cards)
    }

    static func picture(_ w: CGFloat, _ h: CGFloat, _ color: NSColor, _ mark: String) throws -> Data {
        let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: Int(w), pixelsHigh: Int(h), bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true,
                                   isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
        NSGraphicsContext.saveGraphicsState()
        NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
        color.setFill(); NSRect(x: 0, y: 0, width: w, height: h).fill()
        NSColor.white.withAlphaComponent(0.35).setFill(); NSBezierPath(ovalIn: NSRect(x: w * 0.5, y: h * 0.4, width: h * 0.6, height: h * 0.6)).fill()
        (mark as NSString).draw(at: NSPoint(x: w * 0.1, y: h * 0.1), withAttributes: [.font: NSFont.boldSystemFont(ofSize: h * 0.4), .foregroundColor: NSColor.white])
        NSGraphicsContext.restoreGraphicsState()
        return try XCTUnwrap(rep.representation(using: .jpeg, properties: [.compressionFactor: 0.8]))
    }

    static func updated(_ i: Int) -> String { "2026-12-01T09:00:00+09:00" }
    func path(_ i: Int) -> String { "items/\(Self.id(i))-post.md" }

    func writeItem(_ i: Int, _ p: Post, books: [String]) throws {
        let list = books.isEmpty ? "collections: []" : "collections:\n" + books.map { "  - \($0)" }.joined(separator: "\n")
        try "---\nid: \(Self.id(i))\ntype: clip\ntitle: 見本\n\(list)\ntags: []\nstatus: inbox\ncreated: \(Self.updated(i))\nupdated: \(Self.updated(i))\n---\n## メモ\n\n自分のメモ\n\n## 本文\n\n\(p.text)\n"
            .write(to: root.appendingPathComponent(path(i)), atomically: true, encoding: .utf8)
    }

    /// CLI が作る索引の代わり。`updated` は、あとの索引がファイルに追いついたことにするときに渡す
    func publish(_ posts: [Post], pasted: [Int: [String]], books: [(String, String)] = [(WallFixture.ui, "UI の参考"), (WallFixture.tool, "道具")],
                 cards: Bool = true, updated: [Int: String] = [:]) throws {
        func q(_ s: String) -> String { "'" + s.replacingOccurrences(of: "'", with: "''") + "'" }
        let file = root.appendingPathComponent("index/library.sqlite")
        try? FileManager.default.removeItem(at: file)
        var db: OpaquePointer?
        XCTAssertEqual(sqlite3_open(file.path, &db), SQLITE_OK)
        var sql = """
        CREATE TABLE items (id TEXT PRIMARY KEY, path TEXT, type TEXT, title TEXT, url TEXT, site TEXT, status TEXT, created TEXT, updated TEXT,
          published TEXT, thumbnail TEXT, excerpt TEXT, capture_state TEXT, watch_state TEXT, video_id TEXT, channel_name TEXT, duration INTEGER, shorts INTEGER);
        CREATE TABLE item_collections (item_id TEXT, collection_id TEXT);
        CREATE INDEX icc ON item_collections(collection_id);
        CREATE INDEX ici ON item_collections(item_id);
        CREATE TABLE item_tags (item_id TEXT, tag TEXT);
        CREATE INDEX iti ON item_tags(item_id);
        CREATE TABLE collections (id TEXT PRIMARY KEY, path TEXT, title TEXT, kind TEXT, "order" INTEGER, excerpt TEXT);
        CREATE TABLE collection_parents (collection_id TEXT, parent_id TEXT);
        CREATE TABLE conflicts (id TEXT, kind TEXT, paths TEXT, detail TEXT);
        BEGIN;
        INSERT INTO collections VALUES('01hx2kq8w3e5r7t9y1v3j5m7xx','c','X ブックマーク','normal',0,'');
        """
        if cards { sql += "CREATE TABLE cards (item_id TEXT PRIMARY KEY, text TEXT, images TEXT, quote_author TEXT, quote_text TEXT) WITHOUT ROWID;" }
        for b in books { sql += "INSERT INTO collections VALUES('\(b.0)','collections/\(b.0).md',\(q(b.1)),'scrapbook',0,'');" }
        for (i, p) in posts.enumerated() {
            let id = Self.id(i), minute = 59 - i % 60, hour = 23 - (i / 60) % 24, day = 28 - (i / 1440) % 28, month = 12 - (i / 40320) % 12
            let made = String(format: "2026-%02d-%02dT%02d:%02d:00+09:00", month, day, hour, minute)
            sql += "INSERT INTO items(id,path,type,title,url,site,status,created,updated,excerpt) VALUES('\(id)','\(path(i))','clip',\(q("\(p.name) (@\(p.handle)): 冒頭")),'https://x.com/\(p.handle)/status/\(i + 1)','x.com','inbox','\(made)','\(updated[i] ?? Self.updated(i))',\(q(p.text)));"
            let urls = p.images.indices.map { "\"\(Self.imageURL(i, $0).absoluteString)\"" }.joined(separator: ",")
            if cards { sql += "INSERT INTO cards VALUES('\(id)',\(q(p.text)),'[\(urls)]',\(p.quote.map { q($0.0) } ?? "NULL"),\(p.quote.map { q($0.1) } ?? "NULL"));" }
            for b in pasted[i] ?? [] { sql += "INSERT INTO item_collections VALUES('\(id)','\(b)');" }
        }
        XCTAssertEqual(sqlite3_exec(db, sql + "COMMIT;", nil, nil, nil), SQLITE_OK, String(cString: sqlite3_errmsg(db)))
        sqlite3_close(db)
        let data = try Data(contentsOf: file)
        let sum = SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined()
        let m: [String: Any] = ["version": 1, "generation": Int.random(in: 1...1_000_000), "built_at": "2026-12-29T00:00:00Z", "counts": ["items": posts.count],
                                "files": ["library.sqlite": ["sha256": sum, "bytes": data.count]]]
        try JSONSerialization.data(withJSONObject: m).write(to: root.appendingPathComponent("index/manifest.json"))
    }

    /// 索引を読み、壁を開いて、カードが並ぶまで待つ
    func openWall(_ f: ItemFilter = .xPosts, width: CGFloat = 1208) async throws {
        await model.reloadIndex()
        XCTAssertNil(model.problem)
        model.go(to: f)
        model.wall.resize(width: width)
        try await settle()
    }

    /// 幅を変えたあとの、並べ直しが済むまで待つ
    func rearranged() async throws {
        for _ in 0..<300 {
            try await Task.sleep(for: .milliseconds(20))
            if !model.wall.isMoving { return }
        }
        XCTFail("並べ直しが終わらない")
    }

    /// 読み込みが済むまで待つ。前のカードが並んでいるだけでは、続きを読み終えたとは言えない
    func settle() async throws {
        for _ in 0..<500 {
            try await Task.sleep(for: .milliseconds(20))
            if model.wall.isSettled, model.wall.isEmpty || !model.wall.columns.joined().isEmpty { break }
        }
        try await Task.sleep(for: .milliseconds(60))
    }
}
