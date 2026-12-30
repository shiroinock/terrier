import SwiftUI
import TerrierKit

/// 投稿を、壁に貼ったように石積みで並べる画面(X のブックマークと、スクラップブック)。
struct WallView: View {
    @Bindable var model: LibraryModel
    @Bindable var wall: WallModel

    var body: some View {
        GeometryReader { geo in
            // スクロールバーをいつも出す設定では、その分を空けておく(出たり消えたりするたびに、幅が変わらないように)
            let w = max(1, geo.size.width - WallScroller.lane)
            ScrollView {
                WallCards(wall: wall).padding(.bottom, wall.picked.isEmpty ? 0 : PickBar.room).frame(width: w).frame(maxWidth: .infinity, alignment: .leading)
            }
            .onAppear { wall.resize(width: w) }
            .onChange(of: w) { _, w in wall.resize(width: w) }
        }
        .background(Lievre.bg)
        .overlay { if wall.isEmpty { empty } }
        .safeAreaInset(edge: .top, spacing: 0) { notices }
        .overlay(alignment: .bottom) { if !wall.picked.isEmpty, wall.opened == nil { PickBar(wall: wall) } }
        .overlay { if let cell = wall.opened { PostPanel(model: model, wall: wall, cell: cell) } }
        .navigationTitle(model.title(for: model.filter))
        .navigationSubtitle("\(wall.ids.count) 件")
        .searchable(text: $model.search, placement: .toolbar, prompt: "題・URL・タグ・本文の抜粋を探す")
        .toolbar {
            ToolbarItemGroup {
                Slider(value: $wall.targetWidth, in: WallModel.widths, step: 40) { Text("カードの大きさ") }
                    .labelsHidden().frame(width: 110).help("カードの大きさ")
                if model.filter == .xPosts {
                    Picker("絞り込み", selection: $wall.onlyUnpasted) {
                        Text("すべて").tag(false)
                        Text("まだ貼っていない").tag(true)
                    }
                    .pickerStyle(.segmented)
                }
            }
        }
    }

    @ViewBuilder private var notices: some View {
        VStack(spacing: 0) {
            if wall.needsNewIndex { notice("索引が古い形なので、画像と引用が出ない。CLI の terrier を新しくすると、次の取り込みで出る。", Lievre.warning, Lievre.warningSoft) }
            if let p = wall.problem { notice(p, Lievre.danger, Lievre.dangerSoft) }
        }
    }

    private func notice(_ t: String, _ fg: Color, _ bg: Color) -> some View {
        Text(t).font(.callout).foregroundStyle(fg).padding(.horizontal, 16).padding(.vertical, 8)
            .frame(maxWidth: .infinity, alignment: .leading).background(bg)
    }

    private var empty: some View {
        Placeholder(icon: model.filter == .xPosts ? "bookmark" : "square.on.square",
                    title: model.search.isEmpty ? "まだ何も無い" : "見つからない",
                    message: !model.search.isEmpty ? "「\(model.search)」に合うものは無い。"
                        : model.filter != .xPosts ? "「X のブックマーク」でカードを開いて、このスクラップブックに入れる。"
                        : wall.onlyUnpasted ? "どの投稿も、スクラップブックに貼ってある。" : "X のブックマークを取り込むと、ここに並ぶ。") {}
    }
}

/// 並べたカード。窓の幅が変わっても、ここの body は流れない(幅を見るのは `WallLayout` だけ)
private struct WallCards: View {
    let wall: WallModel

    var body: some View {
        WallLayout(columns: wall.columns.count, height: wall.contentHeight) {
            ForEach(wall.shown, id: \.self) { id in
                if let cell = wall.cells[id], let spot = wall.spot[id] {
                    WallCard(wall: wall, cell: cell, pictureHeight: spot.picture, textWidth: wall.layoutWidth)
                        .layoutValue(key: WallLayout.Place.self, value: spot)
                        .transition(.opacity)
                }
            }
        }
        .background { WallScroller.Finder(scroller: wall.scroller) }
    }
}

/// カードを、決めてある列と高さに置く。幅は、いまの幅で列が端から端まで埋まるように、置くたびに決める
private struct WallLayout: Layout {
    struct Place: LayoutValueKey { static let defaultValue = WallModel.Spot(column: 0, y: 0, picture: 0, height: 0) }
    let columns: Int
    let height: CGFloat

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        CGSize(width: proposal.width ?? 0, height: height)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        let w = WallModel.fill(bounds.width, columns: max(1, columns))
        for v in subviews {
            let s = v[Place.self]
            v.place(at: CGPoint(x: bounds.minX + WallModel.gap + CGFloat(s.column) * (w + WallModel.gap), y: bounds.minY + s.y),
                    proposal: ProposedViewSize(width: w, height: s.height))
        }
    }
}

/// 壁の 1 枚
struct WallCard: View {
    let wall: WallModel
    let cell: WallCell
    let pictureHeight: CGFloat
    /// 高さを測ったときの幅。幅が変わっているあいだは、いまの幅と違う
    let textWidth: CGFloat

    var body: some View {
        let isPicked = wall.picked.contains(cell.id)
        // ⌘ を押しながらなら、開かずに選ぶ
        Button { if NSEvent.modifierFlags.contains(.command) { wall.togglePick(cell.id) } else { wall.open(cell.id) } } label: {
            VStack(alignment: .leading, spacing: 0) {
                if !cell.images.isEmpty {
                    Mosaic(wall: wall, cell: cell).frame(maxWidth: .infinity).frame(height: pictureHeight).clipped()
                }
                Resting(width: textWidth) { CardText(cell: cell, books: wall.bookNames(of: cell.id)).equatable() }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            .background(Lievre.surfaceRaised)
            .clipShape(RoundedRectangle(cornerRadius: 10))
            .overlay(RoundedRectangle(cornerRadius: 10).strokeBorder(isPicked ? Lievre.accent : Lievre.border, lineWidth: isPicked ? 3 : 1))
            .overlay(alignment: .topTrailing) {
                if isPicked {
                    Image(systemName: "checkmark.circle.fill").font(.title2).symbolRenderingMode(.palette)
                        .foregroundStyle(Lievre.surfaceRaised, Lievre.accent).padding(8)
                }
            }
            .contentShape(RoundedRectangle(cornerRadius: 10))
        }
        .buttonStyle(.plain)
        .contextMenu { CardMenu(wall: wall, cell: cell) }
        .accessibilityLabel("\(cell.author)、\(cell.text)")
        .accessibilityAddTraits(isPicked ? .isSelected : [])
    }
}

/// 幅が変わっているあいだ、文を折り返し直さない(毎こま全部を組み直すと、がたつく)。前の幅のまま置き、狭くなるときだけ縮めて収める
private struct Resting<Content: View>: View {
    let width: CGFloat
    @ViewBuilder let content: Content

    var body: some View {
        Color.clear.overlay(alignment: .topLeading) {
            content.frame(width: width, alignment: .topLeading).fixedSize()
        }
        .visualEffect { [width] v, g in v.scaleEffect(min(1, g.size.width / width), anchor: .topLeading) }
    }
}

/// カードの、画像より下の部分。高さを測るのにも同じものを使うので、状態を持たない
struct CardText: View, Equatable {
    let cell: WallCell
    let books: [String]

    var body: some View {
        let textOnly = cell.images.isEmpty
        VStack(alignment: .leading, spacing: 8) {
            if !cell.brief.isEmpty {
                Text(verbatim: cell.brief).font(textOnly ? .title3 : .callout).lineSpacing(textOnly ? 3 : 1)
                    .foregroundStyle(Lievre.text).lineLimit(textOnly ? 9 : 2).multilineTextAlignment(.leading)
            }
            if let q = cell.briefQuote {
                VStack(alignment: .leading, spacing: 5) {
                    if let a = cell.quoteAuthor { Text(verbatim: a).font(.caption).foregroundStyle(Lievre.muted).lineLimit(1) }
                    Text(verbatim: q).font(.callout).foregroundStyle(Lievre.text).lineLimit(textOnly ? 6 : 3).multilineTextAlignment(.leading)
                }
                .padding(10).frame(maxWidth: .infinity, alignment: .leading)
                .overlay(RoundedRectangle(cornerRadius: 8).strokeBorder(Lievre.border))
            }
            Byline(cell: cell)
            if !books.isEmpty { HStack(spacing: 4) { ForEach(books, id: \.self) { Chip(text: $0, tone: .accent) } } }
        }
        .fixedSize(horizontal: false, vertical: true)
        .padding(textOnly ? 16 : 12)
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

struct Byline: View {
    let cell: WallCell
    var size: CGFloat = 18

    var body: some View {
        HStack(spacing: 6) {
            Circle().fill(Lievre.accentSoft).frame(width: size, height: size)
                .overlay(Text(verbatim: cell.initial)
                    .font(.system(size: size * 0.5, weight: .bold)).foregroundStyle(Lievre.accent))
            Text(verbatim: cell.author).foregroundStyle(Lievre.muted).lineLimit(1)
            Text("· \(DateText.short(cell.item.published ?? cell.item.created))").foregroundStyle(Lievre.subtle).lineLimit(1).layoutPriority(1)
        }
        .font(.caption)
    }
}

/// 複数の画像の組み方(2 枚は左右、3 枚は左に大きく、4 枚は田の字)
private struct Mosaic: View {
    let wall: WallModel
    let cell: WallCell

    var body: some View {
        let u = cell.images
        if u.count == 1 {
            picture(u[0])
        } else {
            HStack(spacing: 2) {
                VStack(spacing: 2) { picture(u[0]); if u.count > 3 { picture(u[2]) } }
                VStack(spacing: 2) { picture(u[1]); if u.count == 3 { picture(u[2]) } else if u.count > 3 { picture(u[3]) } }
            }
        }
    }

    private func picture(_ u: URL) -> some View {
        PictureView(wall: wall, itemID: cell.id, url: u, pixels: wall.pixels, fill: true)
    }
}

/// X の画像 1 枚。見えているあいだだけ持ち、見えたときに取る
struct PictureView: View {
    let wall: WallModel
    let itemID: String
    let url: URL
    let pixels: Int
    let fill: Bool
    @State private var image: CGImage?
    @State private var failed = false
    @State private var shownURL: URL?
    private struct Want: Hashable { let url: URL, pixels: Int }

    var body: some View {
        Color.clear
            .overlay {
                if let image {
                    Image(decorative: image, scale: 2).resizable().aspectRatio(contentMode: fill ? .fill : .fit)
                } else if failed {
                    VStack(spacing: 6) { Image(systemName: "photo"); Text("画像を取れない").font(.caption) }.foregroundStyle(Lievre.subtle)
                }
            }
            .background(fill || image == nil ? Lievre.surfaceSunken : .clear)
            .clipped()
            .task(id: Want(url: url, pixels: pixels)) { await load() }
            .onDisappear { image = nil }
    }

    private func load() async {
        if shownURL != url { image = nil }   // 大きさだけが変わったときは、読み直すまで今のものを出しておく
        failed = false
        var wait = 6.0
        while !Task.isCancelled {
            do {
                let p = try await wall.pictures.picture(itemID: itemID, url: url)
                let i = await PictureMemory.image(p.file, pixels: pixels)
                guard !Task.isCancelled else { return }
                image = i
                shownURL = url
                failed = i == nil
                wall.learned(url, aspect: p.aspect, itemID: itemID)
                return
            } catch {
                guard !Task.isCancelled else { return }
                failed = true
                // つながらないだけなら、見えているあいだ、間を空けて聞き直す
                guard error is URLError || (error as? PictureStore.Failure)?.mayPass == true else { return }
                try? await Task.sleep(for: .seconds(wait))
                wait = min(60, wait * 2)
            }
        }
    }
}
