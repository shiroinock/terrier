import SwiftUI
import XCTest
@testable import Terrier
@testable import TerrierKit

/// 窓の幅を変えたとき・サイドバーを開け閉めしたときの、1 こまごとの時間(画面は出さない)
@MainActor
final class WallMotionTests: XCTestCase {
    func testMotionFrames() async throws {
        let sample = WallFixture.sample()
        let f = try WallFixture(self, posts: (0..<240).map { sample[$0 % sample.count] })
        try await f.openWall()
        f.model.wall.load(180)
        for _ in 0..<200 where f.model.wall.columns.joined().count < 240 { try await Task.sleep(for: .milliseconds(20)) }
        let host = NSHostingView(rootView: WallView(model: f.model, wall: f.model.wall))
        let win = NSWindow(contentRect: CGRect(x: 0, y: 0, width: 1150, height: 900), styleMask: [.titled], backing: .buffered, defer: false)
        win.contentView = host
        func frame(_ w: CGFloat) async throws -> Double {
            let t = Date()
            win.setContentSize(CGSize(width: w, height: 900))
            host.layoutSubtreeIfNeeded()
            host.displayIfNeeded()
            await Task.yield()
            host.layoutSubtreeIfNeeded()
            let ms = Date().timeIntervalSince(t) * 1000
            try await Task.sleep(for: .milliseconds(max(1, Int(16 - ms))))
            return ms
        }
        for _ in 0..<10 { _ = try await frame(1150) }
        try await Task.sleep(for: .seconds(1))
        for (name, from, to) in [("サイドバーを閉じる", 1150.0, 1382.0), ("サイドバーを開ける", 1382, 1150), ("窓を狭める", 1150, 760), ("窓を広げる", 760, 1900)] {
            var ms: [Double] = [], moves = 0
            func spots() -> [String: Int] { Dictionary(uniqueKeysWithValues: f.model.wall.columns.enumerated().flatMap { c, ids in ids.map { ($0, c) } }) }
            var was = spots()
            for i in 1...18 {
                let p = Double(i) / 18, e = p * p * (3 - 2 * p)
                ms.append(try await frame(from + (to - from) * e))
                let now = spots()
                moves += now.filter { was[$0.key] != $0.value }.count
                was = now
            }
            var after = 0.0
            for _ in 0..<40 { let t = Date(); _ = try await frame(to); after = max(after, Date().timeIntervalSince(t) * 1000 - 16) }
            let s = ms.sorted()
            print("FRAMES \(name) \(ms.map { String(Int($0)) }.joined(separator: " ")) 列を移った回数 \(moves)")
            print("MEASURE \(name): 1 こま 中央 \(String(format: "%.1f", s[9])) ms・最長 \(String(format: "%.1f", s[17])) ms・16ms 超え \(ms.filter { $0 > 16.7 }.count)/18、止まったあとの最長 \(String(format: "%.1f", after)) ms")
        }
    }

    /// 本物の NSScrollView で:深くまで見ているところで幅を変えても、いちばん上のカードが同じ高さに残る(動きの途中も)
    func testScrollPlaceIsKept() async throws {
        let sample = WallFixture.sample()
        let f = try WallFixture(self, posts: (0..<600).map { sample[$0 % sample.count] }, pictures: false)
        try await f.openWall()
        let w = f.model.wall
        w.load(500); try await f.settle()
        let host = NSHostingView(rootView: WallView(model: f.model, wall: w))
        let win = NSWindow(contentRect: CGRect(x: 0, y: 0, width: 1208, height: 900), styleMask: [.titled], backing: .buffered, defer: false)
        win.contentView = host
        host.layoutSubtreeIfNeeded(); try await Task.sleep(for: .milliseconds(200))
        XCTAssertNotNil(w.scroller.view, "NSScrollView が見つからない")
        w.scroller.scroll(to: 6000); try await Task.sleep(for: .milliseconds(200))
        func top() throws -> (String, CGFloat) {
            let v = try XCTUnwrap(w.scroller.visible)
            return try XCTUnwrap(w.shown.map { ($0, w.frame($0)) }.filter { $0.1.maxY > v.minY }.min { abs($0.1.minY - v.minY) < abs($1.1.minY - v.minY) }.map { ($0.0, $0.1.minY - v.minY) })
        }
        XCTAssertEqual(try XCTUnwrap(w.scroller.visible).minY, 6000, accuracy: 1)
        for width in [1440.0, 1208, 700, 1900] {
            let (id, at) = try top()
            win.setContentSize(CGSize(width: width, height: 900)); host.layoutSubtreeIfNeeded()
            try await Task.sleep(for: .milliseconds(20))
            XCTAssertEqual(w.frame(id).minY - w.scroller.visible!.minY, at, accuracy: 1, "動いているあいだ \(width)")
            try await f.rearranged(); try await Task.sleep(for: .milliseconds(400))
            XCTAssertEqual(w.frame(id).minY - w.scroller.visible!.minY, at, accuracy: 1, "並べ直したあと \(width)")
            XCTAssertTrue(w.shown.contains(id))
            let doc = try XCTUnwrap(w.scroller.view?.documentView)
            XCTAssertEqual(w.cardWidth, w.layoutWidth, "止まったら、測った幅と描く幅は同じ")
            XCTAssertEqual(w.columns.compactMap(\.first).map { w.frame($0).maxX }.max()! + WallModel.gap, width - WallScroller.lane, accuracy: 0.5)
            XCTAssertGreaterThanOrEqual(doc.frame.width, width - WallScroller.lane - 0.5)
        }
    }

    /// 同じ壁を 2 つの窓で開いても、どちらの見えている所にもカードがある
    func testTwoWindows() async throws {
        let f = try WallFixture(self, posts: (0..<600).map { .init(text: "作り物 \($0)") })
        try await f.openWall()
        let w = f.model.wall
        w.load(500); try await f.settle()
        let wins = (0..<2).map { _ in
            let win = NSWindow(contentRect: CGRect(x: 0, y: 0, width: 1208, height: 900), styleMask: [.titled], backing: .buffered, defer: false)
            win.contentView = NSHostingView(rootView: WallView(model: f.model, wall: w))
            win.contentView?.layoutSubtreeIfNeeded()
            return win
        }
        try await Task.sleep(for: .milliseconds(200))
        XCTAssertEqual(w.scroller.allVisible.count, 2)
        for y in [4000.0, 0, 6000] {
            w.scroller.scroll(to: y)
            try await Task.sleep(for: .milliseconds(100))
            for v in w.scroller.allVisible { XCTAssertTrue(w.shown.contains { w.frame($0).intersects(CGRect(x: 0, y: v.midY - 100, width: 400, height: 200)) }) }
        }
        _ = wins
    }
}
