import SwiftUI
import TerrierKit

/// 1 件を開いて、スクラップブックに入れる面。壁の上に重ねる
struct PostPanel: View {
    let model: LibraryModel
    let wall: WallModel
    let cell: WallCell
    @State private var shown = 0
    @State private var full: String?

    var body: some View {
        ZStack {
            Color.black.opacity(0.45).contentShape(Rectangle()).onTapGesture { wall.close() }
                .accessibilityHidden(true)
            HStack(spacing: 0) {
                if cell.images.isEmpty {
                    ScrollView { words.padding(24) }.frame(maxWidth: .infinity, maxHeight: .infinity)
                } else {
                    gallery
                }
                Divider()
                side.frame(width: 330)
            }
            .background(Lievre.surface)
            .clipShape(RoundedRectangle(cornerRadius: 12))
            .frame(maxWidth: cell.images.isEmpty ? 860 : 1080, maxHeight: 640)
            .shadow(radius: 30)
            .padding(24)
        }
        .task(id: cell.id) { await loadFull() }
    }

    private var gallery: some View {
        VStack(spacing: 12) {
            PictureView(wall: wall, itemID: cell.id, url: cell.images[min(shown, cell.images.count - 1)], pixels: PictureStoreSize.full, fill: false)
            if cell.images.count > 1 {
                HStack(spacing: 8) {
                    ForEach(Array(cell.images.enumerated()), id: \.offset) { i, u in
                        Button { shown = i } label: {
                            PictureView(wall: wall, itemID: cell.id, url: u, pixels: 200, fill: true).frame(width: 96, height: 64)
                                .clipShape(RoundedRectangle(cornerRadius: 5))
                                .overlay(RoundedRectangle(cornerRadius: 5).strokeBorder(i == shown ? Lievre.accent : .clear, lineWidth: 3))
                        }
                        .buttonStyle(.plain).accessibilityLabel("画像 \(i + 1)")
                    }
                }
            }
        }
        .padding(20).frame(maxWidth: .infinity, maxHeight: .infinity).background(Lievre.surfaceSunken)
    }

    private var words: some View {
        VStack(alignment: .leading, spacing: 12) {
            if let full {
                MarkdownView(markdown: full)
            } else {
                if !cell.text.isEmpty { Text(verbatim: cell.text).font(.title3).lineSpacing(3).textSelection(.enabled) }
                if let q = cell.quoteText {
                    VStack(alignment: .leading, spacing: 5) {
                        if let a = cell.quoteAuthor { Text(verbatim: a).font(.caption).foregroundStyle(Lievre.muted) }
                        Text(verbatim: q).textSelection(.enabled)
                    }
                    .padding(10).frame(maxWidth: .infinity, alignment: .leading)
                    .overlay(RoundedRectangle(cornerRadius: 8).strokeBorder(Lievre.border))
                }
            }
        }
        .foregroundStyle(Lievre.text).frame(maxWidth: .infinity, alignment: .leading)
    }

    private var side: some View {
        VStack(alignment: .leading, spacing: 14) {
            Byline(cell: cell, size: 26)
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    if !cell.images.isEmpty { words; Divider() }
                    BookPicker(wall: wall, itemID: cell.id)
                }
            }
            if let p = wall.problem { Text(p).font(.caption).foregroundStyle(Lievre.danger).lineLimit(4) }
            HStack {
                if let u = cell.page { Link(cell.pageLabel, destination: u).buttonStyle(.bordered) }
                Spacer()
                Button { wall.handOver([cell.id]) } label: { Label("garenne に渡す", systemImage: "arrow.up.forward.app") }
                    .disabled(wall.isHanding)
                Button("閉じる") { wall.close() }.keyboardShortcut(.cancelAction)
            }
        }
        .padding(20).foregroundStyle(Lievre.text)
    }

    /// 索引の文は 600 字まで、X 以外の資料は題だけなので、足りないときはファイルから読む
    private func loadFull() async {
        shown = 0
        full = nil
        guard cell.isCut || cell.handle == nil, let root = model.root else { return }
        let path = wall.resolvePath(cell.item.path)
        let body = await Task.detached(priority: .userInitiated) { try? ItemStore.load(root: root, path: path).body }.value
        guard !Task.isCancelled, let body else { return }
        let text = cell.isCut ? Self.section("本文", of: body) ?? body : body
        if !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { full = text }
    }

    /// 「## 見出し」の下の文。取り込んだ本文の中の見出しは ### 以下に下げてあるので、次の ## までがその節
    static func section(_ heading: String, of body: String) -> String? {
        let lines = body.components(separatedBy: "\n")
        guard let i = lines.firstIndex(where: { $0.trimmingCharacters(in: .whitespaces) == "## \(heading)" }) else { return nil }
        var fenced = false
        var out: [String] = []
        for l in lines[(i + 1)...] {
            if l.trimmingCharacters(in: .whitespaces).hasPrefix("```") { fenced.toggle() }
            if !fenced, l.hasPrefix("## ") { break }
            out.append(l)
        }
        return out.joined(separator: "\n")
    }
}

enum PictureStoreSize { static let full = 1200 }

/// 入れる先の一覧。1 件を複数に入れられるので、チェックボックス
struct BookPicker: View {
    let wall: WallModel
    let itemID: String
    @State private var title = ""

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("スクラップブックに入れる").font(.headline)
            if wall.books.isEmpty { Text("まだ無い。名前を付けて作ると、この投稿が入る。").font(.callout).foregroundStyle(Lievre.muted) }
            ForEach(wall.books) { b in
                Toggle(isOn: Binding(get: { wall.collections(of: itemID).contains(b.id) },
                                     set: { wall.set(itemID, in: b.id, to: $0) })) {
                    HStack { Text(verbatim: b.title); Spacer(minLength: 0); Text("\(wall.count(of: b.id))").font(.caption).foregroundStyle(Lievre.subtle) }
                }
                .toggleStyle(.checkbox)
            }
            HStack {
                TextField("", text: $title, prompt: Text("新しいスクラップブックの名前")).textFieldStyle(.roundedBorder).onSubmit(create).disabled(wall.creating)
                    .accessibilityLabel("新しいスクラップブックの名前")
                Button("作る", action: create).disabled(wall.creating || title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
        }
    }

    private func create() {
        let t = title
        Task { if await wall.createBook(t, adding: itemID) != nil { title = "" } }
    }
}
