import SwiftUI
import TerrierKit

struct ItemListView: View {
    @Bindable var model: LibraryModel

    var body: some View {
        List(selection: model.selectionBinding) {
            ForEach(model.items) { item in
                ItemRow(item: item).tag(item.id)
                    .listRowBackground(item.id == model.selection ? Lievre.selected : Color.clear)
            }
            if model.hasMore {
                Button("さらに読み込む") { model.loadMore() }
                    .buttonStyle(.borderless).frame(maxWidth: .infinity)
            }
        }
        .listStyle(.inset)
        .scrollContentBackground(.hidden)
        .background(Lievre.surface)
        .overlay {
            if model.items.isEmpty {
                if model.search.isEmpty {
                    ContentUnavailableView("資料がない", systemImage: "tray", description: Text("この条件に合う資料は無い"))
                } else {
                    ContentUnavailableView.search(text: model.search)
                }
            }
        }
        .navigationTitle(model.title(for: model.filter))
        .navigationSubtitle("\(model.items.count)\(model.hasMore ? "+" : "") 件")
        .searchable(text: $model.search, placement: .toolbar, prompt: "題・URL・タグ・本文の抜粋を探す")
    }
}

struct ItemRow: View {
    let item: Item

    var body: some View {
        HStack(alignment: .top, spacing: 10) {
            Thumb(item: item)
            VStack(alignment: .leading, spacing: 4) {
                Text(item.title.isEmpty ? (item.url ?? "(題なし)") : item.title)
                    .font(.system(.body, weight: .medium))
                    .lineLimit(2)
                HStack(spacing: 6) {
                    if let s = item.channelName ?? item.site { Text(s).foregroundStyle(Lievre.subtle) }
                    Text(DateText.short(item.created)).foregroundStyle(Lievre.subtle)
                    badges
                }
                .font(.caption)
                if !item.tags.isEmpty {
                    HStack(spacing: 4) { ForEach(item.tags.prefix(4), id: \.self) { Chip(text: $0) } }
                }
            }
        }
        .padding(.vertical, 4)
    }

    @ViewBuilder private var badges: some View {
        if item.captureState == "pending" { Chip(text: "取得待ち", tone: .warn) }
        if item.captureState == "failed" { Chip(text: "取得に失敗", tone: .bad) }
        if item.isVideo, item.watchState == "watched" { Chip(text: "視聴済み", tone: .ok) }
        if item.status == "archived" { Chip(text: "アーカイブ") }
    }
}

struct Thumb: View {
    let item: Item

    var body: some View {
        ZStack(alignment: .bottomTrailing) {
            RoundedRectangle(cornerRadius: 5)
                .fill(LinearGradient(colors: [Lievre.accentSoft, Lievre.surfaceSunken], startPoint: .topLeading, endPoint: .bottomTrailing))
            Image(systemName: icon).foregroundStyle(Lievre.accent).frame(maxWidth: .infinity, maxHeight: .infinity)
            if item.isVideo, let d = item.duration {
                Text(DateText.duration(d)).font(.system(size: 10)).foregroundStyle(.white)
                    .padding(.horizontal, 4).background(.black.opacity(0.75), in: RoundedRectangle(cornerRadius: 3)).padding(3)
            }
        }
        .frame(width: 64, height: 48)
    }

    private var icon: String {
        switch item.type {
        case "video": return "play.rectangle.fill"
        case "note": return "note.text"
        default: return "doc.richtext"
        }
    }
}
