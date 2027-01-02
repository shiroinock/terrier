import SwiftUI
import TerrierKit

struct SidebarView: View {
    @Bindable var model: LibraryModel
    @State private var tagsOpen = false
    @State private var naming = false
    @State private var newTitle = ""
    @State private var refused: String?

    private var selection: Binding<ItemFilter?> {
        Binding(get: { model.screen == .items ? model.filter : nil },
                set: { if let f = $0 { model.go(to: f) } })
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
                    Label(model.title(for: .xPosts), systemImage: "bookmark").tag(ItemFilter.xPosts)
                }
                Section("スクラップブック") {
                    ForEach(model.wall.books) { b in
                        HStack {
                            Label(b.title, systemImage: "square.on.square")
                            Spacer()
                            Text("\(model.wall.count(of: b.id))").font(.caption).foregroundStyle(Lievre.frameMuted).monospacedDigit()
                        }
                        .tag(ItemFilter.collection(b.id))
                    }
                    Button { newTitle = ""; naming = true } label: { Label("新しいスクラップブック", systemImage: "plus").foregroundStyle(Lievre.frameMuted) }
                        .buttonStyle(.plain)
                }
                Section {
                    ScreenRow(model: model, screen: .vault, icon: model.vault.state == .open ? "lock.open" : "lock", title: "保管庫", count: 0)
                }
                Section("状況") {
                    ScreenRow(model: model, screen: .conflicts, icon: "exclamationmark.triangle", title: "衝突",
                              count: model.status.conflictCount)
                    ScreenRow(model: model, screen: .ingest, icon: "arrow.down.to.line", title: "取り込み",
                              count: StatusModel.ingestIssueCount(model.manifest, inboxFailed: model.status.inbox?.failed.count ?? 0))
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
        .alert("新しいスクラップブック", isPresented: $naming) {
            TextField("名前", text: $newTitle)
            Button("作る") { let t = newTitle; Task { 
                if let b = await model.wall.createBook(t) { model.go(to: .collection(b.id)) } else { refused = model.wall.problem }
            } }
            Button("やめる", role: .cancel) {}
        }
        .alert("作れなかった", isPresented: Binding(get: { refused != nil }, set: { if !$0 { refused = nil } })) {} message: { Text(refused ?? "") }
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

/// 「衝突」「取り込み」の行。押すと 3 ペインの代わりにその画面が出る。件数は問題のある数(0 なら出さない)。
private struct ScreenRow: View {
    let model: LibraryModel
    let screen: LibraryModel.Screen
    let icon: String
    let title: String
    let count: Int

    var body: some View {
        let active = model.screen == screen
        Button { model.show(screen) } label: {
            HStack {
                Label(title, systemImage: icon)
                Spacer()
                if count > 0 { Text("\(count)").font(.caption).foregroundStyle(Lievre.onFrameWarning).monospacedDigit() }
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .listRowBackground(active ? RoundedRectangle(cornerRadius: 6).fill(Lievre.frameSelected.opacity(0.22)) : nil)
        .accessibilityAddTraits(active ? .isSelected : [])
    }
}

/// 取り込みの状況の要約(manifest の ingest と x)。詳しくは「取り込み」の画面。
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
                let xFailures = StatusModel.xFailureCount(m)
                if xFailures > 0 {
                    Text("X 同期が連続で \(xFailures) 回失敗").foregroundStyle(Lievre.onFrameDanger)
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
