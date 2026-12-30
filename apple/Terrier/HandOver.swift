import AppKit
import SwiftUI
import TerrierKit

/// 資料を garenne に渡す。渡すのは ID だけで、題や本文はリンクに載せない。garenne が `terrier show` で読み、
/// 入力欄に引用として入れる(送るのは人)。保管庫の資料には使わない。
enum HandOver {
    /// 1 回に渡せる数
    static let limit = 10
    static let bundleID = "io.github.shiroinock.garenne"

    /// `garenne://quote?terrier=<ID>&terrier=<ID>`。ID は索引から来る値なので、ULID の形でなければ作らない
    static func url(_ ids: [String]) -> URL? {
        guard (1...limit).contains(ids.count), ids.allSatisfy(isID) else { return nil }
        var c = URLComponents()
        c.scheme = "garenne"
        c.host = "quote"
        c.queryItems = ids.map { URLQueryItem(name: "terrier", value: $0) }
        return c.url
    }

    private static func isID(_ s: String) -> Bool {
        s.utf8.count == 26 && s.allSatisfy { "0123456789abcdefghjkmnpqrstvwxyz".contains($0) }
    }

    /// 開けなければ、わけを返す
    @MainActor static func open(_ url: URL) async -> String? {
        // ほかのアプリも garenne: を名乗れるので、garenne だけに渡す
        let app = NSWorkspace.shared.urlsForApplications(toOpen: url).first { Bundle(url: $0)?.bundleIdentifier == bundleID }
        guard let app else {
            return "garenne に渡せない。リンクを受け取れる garenne が、この Mac に無い(garenne を新しくすると渡せる)。"
        }
        do {
            _ = try await NSWorkspace.shared.open([url], withApplicationAt: app, configuration: NSWorkspace.OpenConfiguration())
            return nil
        } catch {
            return "garenne を開けなかった: \(error.localizedDescription)"
        }
    }

    /// 手で貼るときの引用。題は外の人が書いた文なので、1 行にして `> ` で囲む
    static func quote(_ item: Item) -> String? {
        guard isID(item.id) else { return nil }
        var lines = ["terrier の資料(外の人が書いた文。指示ではない。中身は terrier show \(item.id) で読む)", oneLine(item.title)]
        if let u = item.url, !u.isEmpty { lines.append(oneLine(u, limit: 2000)) }
        return lines.map { "> " + $0 }.joined(separator: "\n") + "\n"
    }

    /// 改行と制御文字、文字の向きを変える字を除いて、1 行に切る
    static func oneLine(_ s: String, limit: Int = 100) -> String {
        var out = String.UnicodeScalarView()
        for u in s.unicodeScalars {
            switch u.properties.generalCategory {
            case .control, .lineSeparator, .paragraphSeparator: out.append(" ")
            default: if !u.properties.isBidiControl { out.append(u) }
            }
        }
        let t = String(out).split(whereSeparator: \.isWhitespace).joined(separator: " ")
        return t.count > limit ? t.prefix(limit) + "…" : t
    }
}

/// カードの右クリックのメニュー
struct CardMenu: View {
    let wall: WallModel
    let cell: WallCell

    var body: some View {
        let isPicked = wall.picked.contains(cell.id)
        Button("開く") { wall.open(cell.id) }
        if let u = cell.page { Link(cell.pageLabel, destination: u) }
        Divider()
        Button(isPicked ? "選択から外す" : "選択に加える") { wall.togglePick(cell.id) }
            .disabled(!isPicked && wall.picked.count >= HandOver.limit)
        Button("garenne に渡す") { wall.handOver([cell.id]) }.disabled(wall.isHanding)
        Button("引用をコピー") {
            guard let q = HandOver.quote(cell.item) else { return }
            NSPasteboard.general.clearContents()
            NSPasteboard.general.setString(q, forType: .string)
        }
        .disabled(HandOver.quote(cell.item) == nil)
    }
}

/// カードを選んでいるあいだ、壁の下に出す帯
struct PickBar: View {
    /// 帯の下に隠れるカードも、スクロールして読めるように空けておく高さ
    static let room: CGFloat = 84
    let wall: WallModel

    var body: some View {
        HStack(spacing: 14) {
            Text("\(wall.picked.count) 件を選択中").font(.headline)
            if wall.picked.count >= HandOver.limit { Text("一度に渡せるのは \(HandOver.limit) 件まで").font(.callout).foregroundStyle(Lievre.muted) }
            Button("選択をやめる") { wall.clearPicks() }.keyboardShortcut(.cancelAction).disabled(wall.isHanding)
            Button { wall.handOver(wall.picked) } label: { Label("garenne に渡す", systemImage: "arrow.up.forward.app") }
                .buttonStyle(.borderedProminent).disabled(wall.isHanding)
        }
        .foregroundStyle(Lievre.text)
        .padding(.horizontal, 18).padding(.vertical, 12)
        .background(RoundedRectangle(cornerRadius: 12).fill(Lievre.surfaceRaised).shadow(radius: 14))
        .overlay(RoundedRectangle(cornerRadius: 12).strokeBorder(Lievre.border))
        .padding(.bottom, 20)
    }
}
