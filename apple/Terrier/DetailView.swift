import SwiftUI
import TerrierKit

/// 閲覧と編集の画面は次の PR。ここでは索引にあるものを読み取り専用で見せる。
struct DetailView: View {
    let model: LibraryModel

    var body: some View {
        if let item = model.selectedItem {
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    Text(item.title.isEmpty ? "(題なし)" : item.title).font(.title2.weight(.semibold))
                    if let u = item.url, let url = URL(string: u) {
                        Link(u, destination: url).font(.callout).lineLimit(2)
                    }
                    HStack(spacing: 6) {
                        Chip(text: item.type, tone: .accent)
                        Chip(text: item.status == "archived" ? "アーカイブ" : "受信箱")
                        if item.isVideo { Chip(text: item.watchState == "watched" ? "視聴済み" : "未視聴", tone: item.watchState == "watched" ? .ok : .plain) }
                        ForEach(item.tags, id: \.self) { Chip(text: $0) }
                    }
                    Divider()
                    if item.excerpt.isEmpty {
                        Text(item.captureState == "pending" ? "本文を取得中" : "本文の抜粋は無い").foregroundStyle(.secondary)
                    } else {
                        Text(item.excerpt).font(.body).lineSpacing(5).textSelection(.enabled)
                    }
                    Divider()
                    Grid(alignment: .leading, horizontalSpacing: 12, verticalSpacing: 4) {
                        meta("作成", DateText.short(item.created))
                        meta("更新", DateText.short(item.updated))
                        if let p = item.published { meta("公開", DateText.short(p)) }
                        meta("ファイル", item.path)
                    }
                    .font(.caption)
                }
                .padding(24)
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        } else {
            ContentUnavailableView("資料を選ぶ", systemImage: "doc.text.magnifyingglass")
        }
    }

    private func meta(_ k: String, _ v: String) -> some View {
        GridRow {
            Text(k).foregroundStyle(Lievre.subtle)
            Text(v).textSelection(.enabled)
        }
    }
}
