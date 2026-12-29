import SwiftUI
import TerrierKit

/// 投稿を、壁に貼ったように石積みで並べる画面(X のブックマークと、スクラップブック)。
struct WallView: View {
    @Bindable var model: LibraryModel
    @Bindable var wall: WallModel

    var body: some View {
        GeometryReader { geo in
            ScrollView {
                HStack(alignment: .top, spacing: WallModel.gap) {
                    ForEach(Array(wall.columns.enumerated()), id: \.offset) { _, ids in
                        LazyVStack(spacing: WallModel.gap) {
                            ForEach(ids, id: \.self) { id in
                                if let cell = wall.cells[id] {
                                    WallCard(wall: wall, cell: cell)
                                        .frame(width: wall.cardWidth, height: wall.height(id), alignment: .top)
                                        .onAppear { wall.appeared(id) }
                                }
                            }
                        }
                        .frame(width: wall.cardWidth)
                    }
                }
                .padding(WallModel.gap)
                .frame(maxWidth: .infinity)
            }
            .id(wall.generation)
            .onAppear { wall.resize(width: geo.size.width) }
            .onChange(of: geo.size.width) { _, w in wall.resize(width: w) }
            .onChange(of: wall.cardWidth) { _, _ in wall.resize(width: geo.size.width) }
        }
        .background(Lievre.bg)
        .overlay { if wall.isEmpty { empty } }
        .safeAreaInset(edge: .top, spacing: 0) { notices }
        .overlay { if let cell = wall.opened { PostPanel(model: model, wall: wall, cell: cell) } }
        .navigationTitle(model.title(for: model.filter))
        .navigationSubtitle("\(wall.ids.count) 件")
        .searchable(text: $model.search, placement: .toolbar, prompt: "題・URL・タグ・本文の抜粋を探す")
        .toolbar {
            ToolbarItemGroup {
                Slider(value: $wall.cardWidth, in: WallModel.widths, step: 40) { Text("カードの大きさ") }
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

/// 壁の 1 枚
struct WallCard: View {
    let wall: WallModel
    let cell: WallCell

    var body: some View {
        Button { wall.open(cell.id) } label: {
            VStack(alignment: .leading, spacing: 0) {
                if !cell.images.isEmpty {
                    Mosaic(wall: wall, cell: cell).frame(width: wall.cardWidth, height: wall.pictureHeight(cell)).clipped()
                }
                CardText(cell: cell, books: wall.bookNames(of: cell.id))
            }
            .frame(maxHeight: .infinity, alignment: .top)
            .background(Lievre.surfaceRaised)
            .clipShape(RoundedRectangle(cornerRadius: 10))
            .overlay(RoundedRectangle(cornerRadius: 10).strokeBorder(Lievre.border))
            .contentShape(RoundedRectangle(cornerRadius: 10))
        }
        .buttonStyle(.plain)
        .accessibilityLabel("\(cell.author)、\(cell.text)")
    }
}

/// カードの、画像より下の部分。高さを測るのにも同じものを使うので、状態を持たない
struct CardText: View {
    let cell: WallCell
    let books: [String]

    var body: some View {
        let textOnly = cell.images.isEmpty
        VStack(alignment: .leading, spacing: 8) {
            if !cell.text.isEmpty {
                Text(verbatim: cell.text).font(textOnly ? .title3 : .callout).lineSpacing(textOnly ? 3 : 1)
                    .foregroundStyle(Lievre.text).lineLimit(textOnly ? 9 : 2).multilineTextAlignment(.leading)
            }
            if let q = cell.quoteText {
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
                .overlay(Text(verbatim: String((cell.handle ?? cell.author).prefix(1)).uppercased())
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
        PictureView(wall: wall, itemID: cell.id, url: u, pixels: Int(wall.cardWidth * 2), fill: true)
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
            .task(id: url) { await load() }
            .onDisappear { image = nil }
    }

    private func load() async {
        image = nil
        failed = false
        var wait = 6.0
        while !Task.isCancelled {
            do {
                let p = try await wall.pictures.picture(itemID: itemID, url: url)
                let i = await PictureMemory.image(p.file, pixels: pixels)
                guard !Task.isCancelled else { return }
                image = i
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
