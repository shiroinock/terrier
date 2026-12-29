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

    func testAPastedPostIsInTheBookBeforeTheIndexKnows() async throws {
        let f = try F(self)
        try await f.openWall()
        let w = f.model.wall
        await w.set(F.id(1), in: F.tool, to: true)?.value
        await w.set(F.id(0), in: F.ui, to: false)?.value
        f.model.go(to: .collection(F.tool)); try await f.settle()
        XCTAssertEqual(w.columns.joined().map { $0 }, [F.id(1)])
        f.model.go(to: .collection(F.ui)); try await f.settle()
        XCTAssertTrue(w.isEmpty)
        // 別の画面を見ているあいだに索引が追いついても、2 重に数えない
        f.model.go(to: .inbox)
        let later = ItemStore.iso(Date().addingTimeInterval(5))
        try f.publish(F.sample(), pasted: [1: [F.tool]], updated: [0: later, 1: later])
        await f.model.reloadIndex()
        XCTAssertEqual([w.count(of: F.ui), w.count(of: F.tool)], [0, 1])
    }

    func testAFailureAmongOthersOnlyTakesItselfBack() async throws {
        let f = try F(self)
        try await f.openWall()
        let w = f.model.wall, id = F.id(1), path = f.root.appendingPathComponent(f.path(1))
        await w.set(id, in: F.ui, to: true)?.value
        let text = try String(contentsOf: path, encoding: .utf8)
        try FileManager.default.removeItem(at: path)
        await w.set(id, in: F.tool, to: true)?.value
        XCTAssertEqual(w.collections(of: id), [F.ui])
        try text.write(to: path, atomically: true, encoding: .utf8)
        // そのあとも、索引に付いていく
        try f.publish(F.sample(), pasted: [:], updated: [1: ItemStore.iso(Date().addingTimeInterval(5))])
        await f.model.reloadIndex(); try await f.settle()
        XCTAssertEqual(w.collections(of: id), [])
    }

    func testThePanelStaysWhileThePostLeavesTheList() async throws {
        let f = try F(self)
        try await f.openWall()
        let w = f.model.wall
        w.onlyUnpasted = true; try await f.settle()
        w.open(F.id(1))
        await w.set(F.id(1), in: F.ui, to: true)?.value
        try f.publish(F.sample(), pasted: [0: [F.ui], 1: [F.ui]], updated: [1: ItemStore.iso(Date().addingTimeInterval(5))])
        await f.model.reloadIndex(); try await f.settle()
        XCTAssertFalse(w.ids.contains(F.id(1)))
        XCTAssertEqual(w.opened?.id, F.id(1), "2 つめに入れる前に閉じない")
        await w.set(F.id(1), in: F.tool, to: true)?.value
        XCTAssertEqual(Set(try file(f, 1).collections), [F.ui, F.tool])
        w.close()
        w.onlyUnpasted = false; try await f.settle()
        XCTAssertNil(w.opened, "ひとりでに開き直さない")
    }

    func testAResolvedConflictUsesTheFileThatIsLeft() async throws {
        let f = try F(self)
        try await f.openWall()
        let kept = "items/\(F.id(1))-post 2.md"
        try FileManager.default.moveItem(at: f.root.appendingPathComponent(f.path(1)), to: f.root.appendingPathComponent(kept))
        f.model.wall.resolvePath = { $0 == f.path(1) ? kept : $0 }
        await f.model.wall.set(F.id(1), in: F.ui, to: true)?.value
        XCTAssertNil(f.model.wall.problem)
        XCTAssertEqual(try ItemStore.load(root: f.root, path: kept).collections, [F.ui])
    }

    func testCutTextIsNoticed() {
        let it = Item(id: "x", path: "", type: "clip", title: "見本 (@m): 文", url: "https://x.com/m/status/1")
        let family = "👨\u{200d}👩\u{200d}👧"
        XCTAssertTrue(WallCell(item: it, card: PostCard(text: family + String(repeating: "あ", count: 590) + "…")).isCut)
        XCTAssertTrue(WallCell(item: it, card: PostCard(text: "短い", quoteText: String(repeating: "あ", count: 300) + "…")).isCut)
        XCTAssertFalse(WallCell(item: it, card: PostCard(text: "つづく…")).isCut)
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
        async let one = w.createBook("二度押し"), two = w.createBook("二度押し")
        let both = await [one, two]
        XCTAssertEqual(both.compactMap { $0 }.count, 1)
        XCTAssertNil(w.problem, "作れたのに、失敗と言わない")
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
        for (a, b) in zip(before, w.columns) { XCTAssertEqual(a, Array(b.prefix(a.count)), "置いたカードは、ほかの列へ移さない") }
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
        // 深くまで見たあとでも、読み足しと索引の読み直しが画面を長く止めない
        f.model.wall.load(20_000)
        for _ in 0..<600 where f.model.wall.columns.joined().count < 20_000 { try await Task.sleep(for: .milliseconds(50)) }
        XCTAssertGreaterThan(f.model.wall.columns.joined().count, 20_000)
        let w = f.model.wall
        func longestStop(_ name: String, _ limit: Double, until done: () -> Bool) async throws {
            var worst = 0.0
            for _ in 0..<2000 {
                let t = Date(); try await Task.sleep(for: .milliseconds(2)); worst = max(worst, Date().timeIntervalSince(t) * 1000)
                if done() { break }
            }
            print("MEASURE \(name) \(Int(worst)) ms"); XCTAssertLessThan(worst, limit, name)
        }
        let n = w.columns.joined().count
        w.appeared(w.ids[n - 1])
        try await longestStop("2 万枚のあとの読み足し(最長の停止)", 1000) { w.columns.joined().count > n }
        try f.publish(posts.dropLast(), pasted: [:])
        await f.model.reloadIndex()
        try await longestStop("2 万枚のあとの索引の読み直し(最長の停止)", 2000) { false || w.ids.count == 49_999 && w.isSettled }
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
        f.model.wall.open(F.id(3))
        try await snap.renderLoaded(window(), size: size, name: "mac-wall-open-light.png")
        f.model.wall.open(F.id(4))
        try await snap.renderLoaded(window(), size: size, name: "mac-wall-open-text-light.png")
        f.model.wall.close()
        XCTAssertEqual(NoNetwork.asked, 0, "手元に写しがあれば、通信しない")
        f.model.go(to: .collection(F.ui))
        try await f.settle()
        try await snap.renderLoaded(window(), size: size, name: "mac-wall-book-light.png")
    }
}
