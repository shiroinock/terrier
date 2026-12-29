import SwiftUI
import XCTest
@testable import Terrier
@testable import TerrierKit

@MainActor
final class WallTests: XCTestCase {
    typealias F = WallFixture

    func file(_ f: F, _ i: Int) throws -> EditableItem { try ItemStore.load(root: f.root, path: f.path(i)) }

    func testWallShowsEveryPostOnceNewestFirst() async throws {
        let f = try F(self)
        try await f.openWall()
        let w = f.model.wall
        XCTAssertEqual(w.columns.count, 4)
        XCTAssertEqual(w.columns.joined().sorted(), (0..<12).map(F.id))
        XCTAssertEqual(w.columns.map(\.first), (0..<4).map { F.id($0) }, "いちばん新しい 4 枚が上")
        XCTAssertEqual(w.cells[F.id(0)]?.author, "架空の設計室")
        XCTAssertTrue(f.model.items.isEmpty, "一覧の側は読まない")
        // 手元に写しのある画像は、置く前から縦横比が分かる
        XCTAssertEqual(try XCTUnwrap(w.aspects[F.imageURL(2, 0)]), 0.72, accuracy: 0.001)
        XCTAssertEqual(NoNetwork.asked, 0)
    }

    func testCardsNeverCutTheirText() async throws {
        let f = try F(self)
        try await f.openWall()
        let w = f.model.wall
        for width in [200.0, 280, 440] {
            w.cardWidth = width
            for id in w.columns.joined() {
                let cell = try XCTUnwrap(w.cells[id])
                let real = NSHostingController(rootView: CardText(cell: cell, books: w.bookNames(of: id)).frame(width: width))
                    .sizeThatFits(in: CGSize(width: width, height: .greatestFiniteMagnitude)).height
                XCTAssertEqual(w.height(id) - w.pictureHeight(cell), real, accuracy: 1)
            }
        }
    }

    func testPastingIntoTwoBooksIsWrittenAndShownBeforeTheIndexCatchesUp() async throws {
        let f = try F(self)
        try await f.openWall()
        let w = f.model.wall, id = F.id(1)
        w.set(id, in: F.ui, to: true)
        let last = w.set(id, in: F.tool, to: true)
        XCTAssertEqual(w.bookNames(of: id), ["UI の参考", "道具"], "書き終わる前から見える")
        await last?.value
        XCTAssertEqual(Set(try file(f, 1).collections), [F.ui, F.tool])
        XCTAssertTrue(try file(f, 1).body.contains("自分のメモ"))
        XCTAssertEqual(w.count(of: F.ui), 2)
        // 索引がまだ古いまま読み直しても、入れたことは消えない
        try f.publish(F.sample() + [F.Post(text: "新しい投稿")], pasted: [0: [F.ui]])
        await f.model.reloadIndex(); try await f.settle()
        XCTAssertEqual(w.collections(of: id), [F.ui, F.tool])
        // 追いついたら、索引の値になる(ほかの所で外したことも分かる)
        try f.publish(F.sample(), pasted: [0: [F.ui], 1: [F.tool]], updated: [1: ItemStore.iso(Date().addingTimeInterval(5))])
        await f.model.reloadIndex(); try await f.settle()
        XCTAssertEqual(w.collections(of: id), [F.tool])
        await w.set(id, in: F.tool, to: false)?.value
        XCTAssertEqual(try file(f, 1).collections, [F.ui], "外したものだけが消える(ファイルにあるほかの入れ先は残す)")
    }

    func testAFailedSaveIsTakenBackAndTold() async throws {
        let f = try F(self)
        try await f.openWall()
        try FileManager.default.removeItem(at: f.root.appendingPathComponent(f.path(1)))
        await f.model.wall.set(F.id(1), in: F.ui, to: true)?.value
        XCTAssertEqual(f.model.wall.collections(of: F.id(1)), [])
        XCTAssertNotNil(f.model.wall.problem)
    }

    func testMakingABook() async throws {
        let f = try F(self)
        try await f.openWall()
        let w = f.model.wall
        let made = await w.createBook("読みもの", adding: F.id(4))
        let b = try XCTUnwrap(made)
        XCTAssertEqual(w.bookNames(of: F.id(4)), ["読みもの"])
        XCTAssertTrue(FileManager.default.fileExists(atPath: f.root.appendingPathComponent(b.path).path))
        XCTAssertTrue(f.model.isWall(.collection(b.id)))
        XCTAssertEqual(f.model.title(for: .collection(b.id)), "読みもの")
        let again = await w.createBook("読みもの")
        XCTAssertNil(again)
        XCTAssertNotNil(w.problem)
    }

    func testBooksAreWallsAndOtherCollectionsAreNot() async throws {
        let f = try F(self, pasted: [0: [F.ui], 3: [F.ui]])
        try await f.openWall(.collection(F.ui))
        XCTAssertEqual(Set(f.model.wall.columns.joined()), [F.id(0), F.id(3)])
        XCTAssertFalse(f.model.isWall(.collection("01hx2kq8w3e5r7t9y1v3j5m7xx")))
        XCTAssertEqual(f.model.tree.map(\.collection.title), ["X ブックマーク"], "スクラップブックは、コレクションの節に出さない")
        XCTAssertTrue(f.model.flatCollections.contains { $0.id == F.ui }, "資料の編集では選べる")
    }

    func testOnlyWhatIsNotPastedYet() async throws {
        let f = try F(self)
        try await f.openWall()
        let w = f.model.wall
        w.onlyUnpasted = true
        try await f.settle()
        XCTAssertEqual(w.ids.count, 11)
        XCTAssertFalse(w.ids.contains(F.id(0)))
    }

    func testAnOldIndexStillShowsWords() async throws {
        let f = try F(self, cards: false)
        try await f.openWall()
        XCTAssertTrue(f.model.wall.needsNewIndex)
        XCTAssertEqual(f.model.wall.columns.joined().count, 12)
        // 古い索引には画像の一覧が無いだけなので、写しを消さない
        let p = await f.model.wall.pictures.cached(itemID: F.id(0), url: F.imageURL(0, 0))
        XCTAssertNotNil(p)
    }

    func testCopiesOfAPostThatIsGoneAreDeleted() async throws {
        let f = try F(self)
        try await f.openWall()
        var posts = F.sample()
        posts[0].images = []; posts[0].text = "X で消されたか非公開になった(2026-12-29 に確かめた)。"
        try f.publish(posts, pasted: [:])
        await f.model.reloadIndex(); try await f.settle()
        XCTAssertFalse(FileManager.default.fileExists(atPath: f.tmp.appendingPathComponent("images/\(F.id(0))").path))
        XCTAssertTrue(FileManager.default.fileExists(atPath: f.tmp.appendingPathComponent("images/\(F.id(2))").path))
        XCTAssertEqual(f.model.wall.cells[F.id(0)]?.images, [])
    }

    func testReadingFurtherDownKeepsWhatIsPlaced() async throws {
        let posts = (0..<200).map { F.Post(text: "作り物の投稿 \($0)") }
        let f = try F(self, posts: posts, pasted: [:])
        try await f.openWall()
        let w = f.model.wall, before = w.columns
        XCTAssertEqual(before.joined().count, 60)
        w.appeared(F.id(3))
        try await f.settle()
        XCTAssertEqual(w.columns.joined().count, 60, "上のほうを見ているうちは読まない")
        w.appeared(F.id(55))
        try await f.settle()
        XCTAssertEqual(w.columns.joined().count, 120)
        for (a, b) in zip(before, w.columns) { XCTAssertEqual(a, Array(b.prefix(a.count))) }
        // 索引が新しくなっても、先頭に戻さない
        let g = w.generation
        try f.publish([F.Post(text: "差し替え")] + posts.dropFirst(), pasted: [:])
        await f.model.reloadIndex(); try await f.settle()
        XCTAssertEqual(w.generation, g)
        XCTAssertEqual(w.columns.joined().count, 120)
    }

    func testAuthor() {
        XCTAssertEqual(WallCell.author(title: "見本 (試し) (@mihon): 文", url: nil).name, "見本 (試し)")
        XCTAssertEqual(WallCell.author(title: "自分で付けた題", url: "https://x.com/mihon/status/1").name, "@mihon")
        XCTAssertEqual(WallCell.author(title: "", url: "https://x.com/i/web/status/1").name, "X の投稿")
    }

    /// 5 万件でも、開くのと読み足すのが重くならない(時間は表に出し、上限はゆるく見る)
    func testFiftyThousandPosts() async throws {
        let posts = (0..<50_000).map { F.Post(text: "作り物の投稿 \($0)。壁に並べる文。") }
        let f = try F(self, posts: [], pasted: [:])
        try f.publish(posts, pasted: [:])
        await f.model.reloadIndex()
        func time(_ name: String, _ limit: Double, _ op: () -> Void) { let t = Date(); op(); let ms = Date().timeIntervalSince(t) * 1000; print("MEASURE \(name) \(Int(ms)) ms"); XCTAssertLessThan(ms, limit, name) }
        f.model.wall.resize(width: 1208)
        time("開く", 3000) { f.model.go(to: .xPosts) }
        try await f.settle()
        XCTAssertEqual(f.model.wall.ids.count, 50_000)
        time("読み足す", 1000) { f.model.wall.appeared(F.id(55)) }
        try await f.settle()
        time("幅を変える(120 枚)", 3000) { f.model.wall.cardWidth = 320 }
    }

    func testRenderWall() async throws {
        let snap = SnapshotTests()
        let f = try F(self, pasted: [0: [F.ui], 3: [F.tool], 4: [F.ui]])
        try await f.openWall()
        // NavigationSplitView は画面の外では描けないので、同じ 2 つの部品を並べる
        func window() -> some View {
            HStack(spacing: 0) { SidebarView(model: f.model).frame(width: 232); WallView(model: f.model, wall: f.model.wall) }.background(Lievre.bg)
        }
        let size = CGSize(width: 1440, height: 900)
        try await snap.renderLoaded(window(), size: size, name: "mac-wall-light.png")
        try await snap.renderLoaded(window(), size: size, name: "mac-wall-dark.png", dark: true)
        f.model.wall.open = F.id(3)
        try await snap.renderLoaded(window(), size: size, name: "mac-wall-open-light.png")
        f.model.wall.open = F.id(4)
        try await snap.renderLoaded(window(), size: size, name: "mac-wall-open-text-light.png")
        f.model.wall.open = nil
        XCTAssertEqual(NoNetwork.asked, 0, "手元に写しがあれば、通信しない")
        f.model.go(to: .collection(F.ui))
        try await f.settle()
        try await snap.renderLoaded(window(), size: size, name: "mac-wall-book-light.png")
    }
}
