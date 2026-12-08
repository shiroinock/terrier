import AppKit
import SwiftUI

/// Lievre のトークン(0.2)の色を SwiftUI に写したもの。Paper / Ink は OS の明暗で切り替わる。
/// 文字は OS の標準(日本語は Hiragino)。IBM Plex を同梱するかは別の判断。
enum Lievre {
    private static func dyn(_ light: UInt32, _ dark: UInt32) -> Color {
        Color(nsColor: NSColor(name: nil) { a in
            let isDark = a.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
            return NSColor(hex: isDark ? dark : light)
        })
    }

    static let bg = dyn(0xf3f4f8, 0x0b0d26)
    static let surface = dyn(0xfbfbfd, 0x11143a)
    static let surfaceRaised = dyn(0xffffff, 0x191d4a)
    static let surfaceSunken = dyn(0xe8eaf2, 0x070920)
    static let text = dyn(0x121640, 0xeceefe)
    static let muted = dyn(0x4a5070, 0xb4b9dc)
    static let subtle = dyn(0x5a6182, 0xa2a8d0)
    static let border = dyn(0xd5d8e4, 0x2b3068)
    static let accent = dyn(0x2424d8, 0xa9b1ff)
    static let accentSoft = dyn(0xe7e8fd, 0x23286c)
    static let selected = dyn(0xd5d8fb, 0x2e358c)
    static let frame = dyn(0x2424d8, 0x191953)
    static let frameHover = dyn(0x3535e4, 0x26266e)
    static let frameLine = dyn(0x5b5bea, 0x3a3a80)
    static let onFrame = Color.white
    static let frameMuted = dyn(0xd6d8ff, 0xc9cbf2)
    static let frameSelected = dyn(0xffffff, 0xdce0ff)
    static let onFrameSelected = dyn(0x1b1ba6, 0x191953)
    static let success = dyn(0x0b6b58, 0x7dd6bf)
    static let successSoft = dyn(0xddf1eb, 0x11352e)
    static let warning = dyn(0x7e5400, 0xeec46a)
    static let warningSoft = dyn(0xf6ebcf, 0x3a3018)
    static let danger = dyn(0xb3261e, 0xff9e91)
    static let dangerSoft = dyn(0xfbe5e2, 0x46211e)
    /// frame 色(いつも濃い青)の上に置く警告の文字色。明暗で変えない
    static let onFrameDanger = Color(nsColor: NSColor(hex: 0xffb4a8))
    static let onFrameWarning = Color(nsColor: NSColor(hex: 0xf5d68a))
}

extension NSColor {
    convenience init(hex: UInt32) {
        self.init(srgbRed: CGFloat((hex >> 16) & 0xff) / 255, green: CGFloat((hex >> 8) & 0xff) / 255,
                  blue: CGFloat(hex & 0xff) / 255, alpha: 1)
    }
}

/// 状態を示す小さな札。
struct Chip: View {
    enum Tone { case plain, accent, ok, warn, bad }
    let text: String
    var tone: Tone = .plain

    var body: some View {
        Text(text)
            .font(.caption2)
            .padding(.horizontal, 7).padding(.vertical, 1)
            .background(bg, in: Capsule())
            .foregroundStyle(fg)
            .lineLimit(1)
    }

    private var bg: Color {
        switch tone {
        case .plain: return Lievre.surfaceSunken
        case .accent: return Lievre.accentSoft
        case .ok: return Lievre.successSoft
        case .warn: return Lievre.warningSoft
        case .bad: return Lievre.dangerSoft
        }
    }

    private var fg: Color {
        switch tone {
        case .plain: return Lievre.muted
        case .accent: return Lievre.accent
        case .ok: return Lievre.success
        case .warn: return Lievre.warning
        case .bad: return Lievre.danger
        }
    }
}
