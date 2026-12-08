import SwiftUI
import TerrierKit

struct SidebarView: View {
    @Bindable var model: LibraryModel
    @State private var tagsOpen = false

    private var selection: Binding<ItemFilter?> {
        Binding(get: { model.filter }, set: { if let f = $0 { model.filter = f } })
    }

    var body: some View {
        VStack(spacing: 0) {
            List(selection: selection) {
                Section {
                    row(.inbox, "tray", model.counts.inbox)
                    row(.all, "tray.full", model.counts.all)
                    row(.unwatched, "play.rectangle", model.counts.unwatched)
                    row(.watched, "checkmark.circle", model.counts.watched)
                    row(.archived, "archivebox", model.counts.archived)
                }
                if !model.tree.isEmpty {
                    Section("コレクション") {
                        OutlineGroup(model.tree, children: \.children) { node in
                            Label(node.collection.title, systemImage: "folder")
                                .tag(ItemFilter.collection(node.collection.id))
                        }
                    }
                }
                if !model.tags.isEmpty {
                    Section {
                        DisclosureGroup("タグ(\(model.tags.count))", isExpanded: $tagsOpen) {
                            ForEach(model.tags, id: \.tag) { t in
                                HStack {
                                    Label(t.tag, systemImage: "tag")
                                    Spacer()
                                    Text("\(t.count)").font(.caption).foregroundStyle(Lievre.frameMuted)
                                }
                                .tag(ItemFilter.tag(t.tag))
                            }
                        }
                    }
                }
            }
            .listStyle(.sidebar)
            .scrollContentBackground(.hidden)
            StatusFooter(model: model)
        }
        .foregroundStyle(Lievre.onFrame)
        // frame の上の部品は、明るい外観でも濃い面の上に置く扱い(文字を白・選択を薄く)にそろえる
        .environment(\.colorScheme, .dark)
        // サイドバーの面は Lievre の frame 色。外観に合わせて切り替わる(明るい外観は Paper の群青、暗い外観は Ink の深い青)。
        // 色の切り替えは、強制した暗い配色の外で解く
        .background(Lievre.frame)
    }

    private func row(_ f: ItemFilter, _ icon: String, _ n: Int) -> some View {
        HStack {
            Label(model.title(for: f), systemImage: icon)
            Spacer()
            Text("\(n)").font(.caption).foregroundStyle(Lievre.frameMuted).monospacedDigit()
        }
        .tag(f)
    }
}

/// 取り込みの状況(manifest の ingest ブロック)。詳しい画面はまだ無い。
struct StatusFooter: View {
    let model: LibraryModel

    var body: some View {
        VStack(alignment: .leading, spacing: 3) {
            Divider().overlay(Lievre.frameLine)
            if let m = model.manifest {
                HStack(spacing: 6) {
                    Circle().fill(m.ingest == nil ? Lievre.onFrameWarning : Color(nsColor: NSColor(hex: 0x6cc3a8))).frame(width: 7, height: 7)
                    Text(m.ingest?.lastRun.map { "取り込み \(DateText.short($0))" } ?? "取り込みはまだ")
                }
                if let n = m.ingest?.captureFailedTotal, n > 0 {
                    Text("本文の取得に失敗 \(n) 件").foregroundStyle(Lievre.onFrameDanger)
                }
                if model.counts.conflicts > 0 {
                    Text("衝突 \(model.counts.conflicts) 件").foregroundStyle(Lievre.onFrameWarning)
                }
                Text("索引 世代 \(m.generation)").foregroundStyle(Lievre.frameMuted)
            }
            if let p = model.problem {
                Text(p).foregroundStyle(Lievre.onFrameDanger).lineLimit(3)
            }
        }
        .font(.caption)
        .padding(.horizontal, 12).padding(.bottom, 8)
    }
}
