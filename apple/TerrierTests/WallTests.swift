import SwiftUI
import XCTest
@testable import Terrier
@testable import TerrierKit

@MainActor
final class WallTests: XCTestCase {
    typealias F = WallFixture

    override func setUp() async throws { NoNetwork.asked = 0 }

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
            w.resize(width: width * 3 + WallModel.gap * 4 + 0.7)
            w.targetWidth = width
            try await f.rearranged()
            let width = w.cardWidth
            for id in w.columns.joined() {
                let cell = try XCTUnwrap(w.cells[id])
                let real = NSHostingController(rootView: CardText(cell: cell, books: w.bookNames(of: id)).frame(width: width))
                    .sizeThatFits(in: CGSize(width: width, height: .greatestFiniteMagnitude)).height
                XCTAssertEqual(w.frame(id).height - w.pictureHeight(id), real, accuracy: 1)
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
        f.model.wall.scroller.pretend = CGRect(x: 0, y: 0, width: 1208, height: 300)
        try await f.openWall()
        let w = f.model.wall
        let before = w.columns
        XCTAssertEqual(before.joined().count, 60)
        w.scroller.pretend?.origin.y = 20
        try await f.settle()
        XCTAssertEqual(w.columns.joined().count, 60, "上のほうを見ているうちは読まない")
        w.scroller.pretend?.origin.y = w.frame(F.id(55)).minY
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
        f.model.wall.scroller.pretend = CGRect(x: 0, y: 0, width: 1208, height: 300)
        f.model.wall.resize(width: 1208)
        time("開く", 3000) { f.model.go(to: .xPosts) }
        try await f.settle()
        XCTAssertEqual(f.model.wall.ids.count, 50_000)
        time("読み足す", 1000) { f.model.wall.scroller.pretend?.origin.y = f.model.wall.frame(F.id(55)).minY }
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
        w.scroller.pretend?.origin.y = w.frame(w.ids[n - 1]).minY
        try await longestStop("2 万枚のあとの読み足し(最長の停止)", 1000) { w.columns.joined().count > n }
        try f.publish(posts.dropLast(), pasted: [:])
        await f.model.reloadIndex()
        try await longestStop("2 万枚のあとの索引の読み直し(最長の停止)", 2000) { false || w.ids.count == 49_999 && w.isSettled }
    }

    /// どの幅でも、端から端まで埋まる
    func testCardsFillTheWidth() async throws {
        for target in [200.0, 280, 440] {
            var n: Int?
            for width in stride(from: 700.0, through: 2000, by: 7) {
                let c = WallModel.columns(in: width, target: target, current: n), w = WallModel.fill(width, columns: c)
                n = c
                XCTAssertEqual(CGFloat(c) * w + CGFloat(c + 1) * WallModel.gap, width, accuracy: 0.01)
                XCTAssertTrue((0.7...1.7).contains(w / target), "目安 \(target)・窓 \(width) で、幅 \(w)")
            }
        }
        // 境目を行き来しても、列の数は変わり続けない
        let edge = 3.5 * (280 + WallModel.gap) + WallModel.gap
        XCTAssertEqual(Set([-8.0, 8, -8, 8].map { WallModel.columns(in: edge + $0, target: 280, current: 3) }), [3])
        XCTAssertEqual(Set([-8.0, 8, -8, 8].map { WallModel.columns(in: edge + $0, target: 280, current: 4) }), [4])
        XCTAssertEqual(WallModel.columns(in: 250, target: 440), 1)
        XCTAssertEqual(WallModel.columns(in: 6000, target: 200), 28)
    }

    /// 動いているあいだは列も高さも変えず、止まってから並べ直す。いちばん上に見えていたカードは、同じ高さに残る
    func testResizingKeepsWhatIsBeingLookedAt() async throws {
        let sample = F.sample()
        let f = try F(self, posts: (0..<240).map { sample[$0 % sample.count] }, pasted: [:], pictures: false)
        try await f.openWall()
        let w = f.model.wall
        w.load(180); try await f.settle()
        w.scroller.pretend = CGRect(x: 0, y: 2500, width: 1208, height: 900)
        let before = w.columns, tall = w.contentHeight
        let top = try XCTUnwrap(w.shown.filter { w.frame($0).maxY > 2500 }.min { abs(w.frame($0).minY - 2500) < abs(w.frame($1).minY - 2500) })
        let at = w.frame(top).minY - 2500
        for width in stride(from: 1208.0, through: 1640, by: 24) {
            w.resize(width: width)
            XCTAssertEqual(w.columns, before)
            XCTAssertEqual(w.contentHeight, tall)
            let right = w.columns.indices.compactMap { c in w.columns[c].first.map { w.frame($0).maxX } }.max()
            XCTAssertEqual(try XCTUnwrap(right), width - WallModel.gap, accuracy: 0.01)
        }
        try await f.rearranged()
        XCTAssertEqual(w.columns.count, 5)
        XCTAssertEqual(w.columns.joined().count, before.joined().count)
        XCTAssertEqual(w.frame(top).minY - w.scroller.pretend!.minY, at, accuracy: 1)
        for col in w.columns { for (a, b) in zip(col, col.dropFirst()) { XCTAssertEqual(w.frame(b).minY - w.frame(a).maxY, WallModel.gap, accuracy: 0.01) } }
    }

    /// 幅を変えているところに索引の読み直し・画像の大きさ・貼り付けが重なっても、壁は空にならず、重ならない
    func testReloadsAndPicturesWhileResizing() async throws {
        let sample = F.sample(), posts = (0..<240).map { sample[$0 % sample.count] }
        let f = try F(self, posts: posts, pasted: [:], pictures: false)
        try await f.openWall()
        let w = f.model.wall
        w.load(180); try await f.settle()
        w.scroller.pretend = CGRect(x: 0, y: 2500, width: 1208, height: 900)
        let top = try XCTUnwrap(w.shown.filter { w.frame($0).maxY > 2500 }.min { abs(w.frame($0).minY - 2500) < abs(w.frame($1).minY - 2500) })
        let at = w.frame(top).minY - 2500, one = try XCTUnwrap(w.shown.first { w.cells[$0]?.images.count == 1 }), tall = w.frame(one).height
        try f.publish(posts, pasted: [:])
        w.resize(width: 900)
        w.learned(try XCTUnwrap(w.cells[one]?.images.first), aspect: 0.6, itemID: one)
        XCTAssertEqual(w.frame(one).height, tall, "動いているあいだは、高さを変えない")
        await f.model.reloadIndex()
        for _ in 0..<60 { XCTAssertFalse(w.columns.joined().isEmpty); XCTAssertGreaterThan(w.scroller.pretend!.minY, 500); try await Task.sleep(for: .milliseconds(10)) }
        try await f.rearranged()
        XCTAssertEqual(w.columns.count, 3)
        XCTAssertEqual(w.columns.joined().count, 240)
        XCTAssertEqual(w.frame(top).minY - w.scroller.pretend!.minY, at, accuracy: 1)
        XCTAssertGreaterThan(w.pictureHeight(one), w.cardWidth * 1.5)
        for col in w.columns { for (a, b) in zip(col, col.dropFirst()) { XCTAssertEqual(w.frame(b).minY - w.frame(a).maxY, WallModel.gap, accuracy: 0.01) } }
    }

    func testManyColumnsStillFitWhileNarrowing() async throws {
        let f = try F(self, posts: (0..<40).map { F.Post(text: "作り物 \($0)") }, pasted: [:])
        f.model.wall.targetWidth = 200
        try await f.openWall(width: 1900)
        let w = f.model.wall
        w.resize(width: 720)
        XCTAssertEqual(w.columns.compactMap(\.first).map { w.frame($0).maxX }.max()!, 720 - WallModel.gap, accuracy: 0.01)
    }

    func testBlankLinesTakeNoRoom() {
        XCTAssertEqual(WallCell.brief("一言。\n\n", keepParagraphs: false), "一言。")
        XCTAssertEqual(WallCell.brief("一言。\n\u{200B}\n \u{3000}\n続き", keepParagraphs: false), "一言。\n続き")
        XCTAssertEqual(WallCell.brief("\n一\n\n\u{2800}\n\n二\n三\n", keepParagraphs: true), "一\n\n二\n三")
        XCTAssertEqual(WallCell.brief(" \n\u{FE0F}", keepParagraphs: true), "")
    }

    func testInitialComesFromTheName() {
        func initial(_ title: String) -> String { WallCell(item: Item(id: "x", path: "", type: "clip", title: title, url: "https://x.com/zzz/status/1"), card: PostCard(text: "a")).initial }
        XCTAssertEqual(initial("見本 はなこ (@mihon): 文"), "見")
        XCTAssertEqual(initial("★ sample (@zzz): 文"), "S")
        XCTAssertEqual(initial("🌲 (@zzz): 文"), "🌲")
        XCTAssertEqual(initial("自分で付けた題"), "Z")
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
        for w in [960.0, 1900] {
            try await snap.renderLoaded(window(), size: CGSize(width: w, height: 900), name: "mac-wall-\(Int(w)).png")
            try await f.rearranged()
        }
        try await snap.renderLoaded(window(), size: size, name: "mac-wall-light.png")
        f.model.wall.open(F.id(3))
        try await snap.renderLoaded(window(), size: size, name: "mac-wall-open-light.png")
        f.model.wall.open(F.id(4))
        try await snap.renderLoaded(window(), size: size, name: "mac-wall-open-text-light.png")
        f.model.wall.close()
        for i in [0, 3, 7] { f.model.wall.togglePick(F.id(i)) }
        try await snap.renderLoaded(window(), size: size, name: "mac-wall-pick-light.png")
        try await snap.renderLoaded(window(), size: size, name: "mac-wall-pick-dark.png", dark: true)
        f.model.wall.clearPicks()
        XCTAssertEqual(NoNetwork.asked, 0, "手元に写しがあれば、通信しない")
        f.model.go(to: .collection(F.ui))
        try await f.settle()
        try await snap.renderLoaded(window(), size: size, name: "mac-wall-book-light.png")
    }
}
