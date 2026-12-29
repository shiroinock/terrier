import AppKit
import SwiftUI

/// 壁のスクロールの場所を、読む・動かす。SwiftUI のスクロール(macOS 14)では、見えている場所を正確に知る方法も、
/// 決めた高さへ動かす方法も無いので、下にある NSScrollView を使う。
@MainActor
final class WallScroller {
    fileprivate(set) weak var view: NSScrollView?
    /// 見えている範囲(中身の座標)が変わった
    var moved: (() -> Void)?

    /// スクロールバーが場所を取る設定のときの、その幅
    static var lane: CGFloat {
        NSScroller.preferredScrollerStyle == .legacy ? NSScroller.scrollerWidth(for: .regular, scrollerStyle: .legacy) : 0
    }

    /// 試験で、画面を出さずに見えている範囲を決める
    var pretend: CGRect? { didSet { if oldValue != pretend { moved?() } } }

    /// 上のツールバーの下に隠れている分は、見えている範囲に入れない
    var visible: CGRect? {
        if let pretend { return pretend }
        guard let v = view else { return nil }
        let b = v.contentView.bounds, top = v.contentView.contentInsets.top
        return CGRect(x: b.minX, y: b.minY + top, width: b.width, height: max(0, b.height - top))
    }

    func scroll(to y: CGFloat) {
        if pretend != nil { pretend?.origin.y = y; return }
        guard let v = view else { return }
        v.documentView?.layoutSubtreeIfNeeded()   // 中身の高さが変わった直後でも、そこまで動かせるように
        let clip = v.contentView, top = clip.contentInsets.top
        let end = max(0, (v.documentView?.frame.height ?? 0) - (clip.bounds.height - top))
        clip.scroll(to: CGPoint(x: clip.bounds.minX, y: min(max(0, y), end) - top))
        v.reflectScrolledClipView(clip)
    }

    /// 中身の後ろに置いて、外側の NSScrollView を見つける
    struct Finder: NSViewRepresentable {
        let scroller: WallScroller
        func makeNSView(context: Context) -> Probe { Probe(scroller) }
        func updateNSView(_ v: Probe, context: Context) {}
    }

    final class Probe: NSView {
        private let scroller: WallScroller
        init(_ s: WallScroller) { scroller = s; super.init(frame: .zero) }
        required init?(coder: NSCoder) { nil }

        override func viewDidMoveToWindow() {
            super.viewDidMoveToWindow()
            NotificationCenter.default.removeObserver(self)
            guard window != nil, let v = enclosingScrollView else { return }
            scroller.view = v
            v.contentView.postsBoundsChangedNotifications = true
            v.contentView.postsFrameChangedNotifications = true
            for n in [NSView.boundsDidChangeNotification, NSView.frameDidChangeNotification] {
                NotificationCenter.default.addObserver(self, selector: #selector(changed), name: n, object: v.contentView)
            }
            changed()
        }

        // 描いている途中に、画面の状態を変えない
        @objc private func changed() { DispatchQueue.main.async { [scroller] in scroller.moved?() } }
        override func hitTest(_ point: NSPoint) -> NSView? { nil }
    }
}
