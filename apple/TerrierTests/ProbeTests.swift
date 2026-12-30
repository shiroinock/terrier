import SwiftUI
import XCTest
@testable import Terrier
@testable import TerrierKit

/// 使い捨ての確かめ。3010 が、読み足す前の壁の端かどうかと、読み足しているあいだに位置が飛ぶかを数で見る
@MainActor
final class ProbeTests: XCTestCase {
    func testProbe() async throws {
        let sample = WallFixture.sample()
        for wait in [false, true, false] {
            let f = try WallFixture(self, posts: (0..<600).map { sample[$0 % sample.count] }, pictures: false)
            try await f.openWall()
            let w = f.model.wall
            func n() -> Int { w.columns.joined().count }
            print("PROBE はじめ: 枚数 \(n()) 高さ \(w.contentHeight) 幅 \(w.cardWidth) 端 \(w.contentHeight - 900) lane \(WallScroller.lane)")
            let host = NSHostingView(rootView: WallView(model: f.model, wall: w))
            let win = NSWindow(contentRect: CGRect(x: 0, y: 0, width: 1208, height: 900), styleMask: [.titled], backing: .buffered, defer: false)
            win.contentView = host
            host.layoutSubtreeIfNeeded(); try await Task.sleep(for: .milliseconds(600))
            print("PROBE 窓に置いた: 枚数 \(n()) 高さ \(w.contentHeight) 幅 \(w.cardWidth) 端 \(w.contentHeight - 900)")
            w.load(500)
            if wait { try await f.settle() }
            w.scroller.scroll(to: 6000)
            var last = ""
            for i in 0..<300 {
                let s = "枚数 \(n()) 読み込み済み \(w.isSettled) 高さ \(Int(w.contentHeight)) 位置 \(w.scroller.visible!.minY)"
                if s != last { print("PROBE 待つ=\(wait) \(i * 10)ms \(s)"); last = s }
                try await Task.sleep(for: .milliseconds(10))
            }
            // 人が送っている途中:読み足しと、少しずつの送りを重ねる。位置が送ったとおりに進むか
            var worst: CGFloat = 0
            for i in 1...120 {
                let y = min(6000 + CGFloat(i) * 60, w.contentHeight - 900)
                w.scroller.scroll(to: y)
                try await Task.sleep(for: .milliseconds(8))
                worst = max(worst, abs(w.scroller.visible!.minY - y))
            }
            print("PROBE 待つ=\(wait) 送りながらのずれ 最大 \(worst) 枚数 \(n())")
            _ = win
        }
    }
}
