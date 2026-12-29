import SwiftUI
import TerrierKit

/// 資料 1 件の閲覧と編集。
struct DetailView: View {
    @Bindable var model: LibraryModel

    var body: some View {
        Group {
            if let item = model.selectedItem {
                ItemDetail(model: model, editor: model.editor, item: item)
                    .id(item.id)
            } else {
                VStack(spacing: 10) {
                    Image(systemName: "doc.text.magnifyingglass").font(.system(size: 34)).foregroundStyle(Lievre.subtle)
                    Text("資料を選ぶ").font(.title3.weight(.semibold)).foregroundStyle(Lievre.text)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
        .background(Lievre.bg)
    }
}

private struct ItemDetail: View {
    let model: LibraryModel
    @Bindable var editor: ItemEditor
    let item: Item

    /// この資料の読み込み済みの中身。選んだ直後は、前の資料の中身が残っていることがあるので、ID が合うときだけ使う
    private var loaded: EditableItem? { editor.itemID == item.id ? editor.base : nil }
    private var isLoadingThis: Bool { editor.itemID != item.id || editor.isLoading }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                if let n = editor.notice { NoticeBanner(notice: n) }
                if editor.isEditing, editor.draft != nil { editForm } else { readView }
                Divider()
                Grid(alignment: .leading, horizontalSpacing: 12, verticalSpacing: 4) {
                    meta("作成", DateText.short(item.created))
                    meta("更新", DateText.short(loaded?.updated ?? item.updated))
                    if let p = item.published { meta("公開", DateText.short(p)) }
                    meta("ファイル", item.path)
                }
                .font(.caption)
            }
            .padding(24)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .toolbar { toolbar }
    }

    // MARK: 読む

    private var readView: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text(item.title.isEmpty ? "(題なし)" : item.title)
                .font(.title2.weight(.semibold)).foregroundStyle(Lievre.text)
            if let u = item.url { urlView(u) }
            HStack(spacing: 6) {
                Chip(text: item.type, tone: .accent)
                Chip(text: item.status == "archived" ? "アーカイブ" : "受信箱")
                if item.isVideo { Chip(text: item.watchState == "watched" ? "視聴済み" : "未視聴", tone: item.watchState == "watched" ? .ok : .plain) }
                ForEach(item.tags, id: \.self) { Chip(text: $0) }
            }
            if item.isVideo { watchButton }
            Divider()
            bodyView
        }
    }

    @ViewBuilder private var bodyView: some View {
        if let b = loaded {
            if b.body.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                Text(item.captureState == "pending" ? "本文を取得中" : "本文は無い").foregroundStyle(Lievre.subtle)
            } else {
                MarkdownView(markdown: b.body)
            }
        } else if isLoadingThis {
            // ファイルが落ちてくるまでは、索引の抜粋を見せる
            VStack(alignment: .leading, spacing: 6) {
                if !item.excerpt.isEmpty { Text(item.excerpt).lineSpacing(5).foregroundStyle(Lievre.muted) }
                HStack(spacing: 6) { ProgressView().controlSize(.small); Text("読み込み中").foregroundStyle(Lievre.subtle) }
            }
        } else if let e = editor.loadError {
            VStack(alignment: .leading, spacing: 6) {
                Text("本文を読めない: \(e)").foregroundStyle(Lievre.danger)
                if !item.excerpt.isEmpty { Text(item.excerpt).lineSpacing(5).foregroundStyle(Lievre.muted) }
            }
        }
    }

    /// 外のリンクは http・https だけを開く(同期されたフォルダの値なので、`file:` などは開かない)
    @ViewBuilder private func urlView(_ u: String) -> some View {
        if let url = URL(string: u), ["http", "https"].contains(url.scheme?.lowercased()) {
            Link(u, destination: url).font(.callout).lineLimit(2)
        } else {
            Text(u).font(.callout).foregroundStyle(Lievre.muted).textSelection(.enabled)
        }
    }

    private var watchButton: some View {
        let watched = (loaded?.watchState ?? item.watchState) == "watched"
        return Button(watched ? "未視聴に戻す" : "視聴済みにする") {
            Task { await model.mutate { await editor.setWatch(root: model.root, to: watched ? "unwatched" : "watched") } }
        }
        .disabled(loaded == nil || editor.isSaving)
    }

    // MARK: 編集

    private var editForm: some View {
        let d = Binding(get: { editor.draft ?? EditableItem(title: "", status: "inbox", tags: [], collections: [], watchState: nil, body: "") },
                        set: { editor.draft = $0 })
        return VStack(alignment: .leading, spacing: 14) {
            LabeledField("題") { TextField("題", text: d.title).textFieldStyle(.roundedBorder).font(.title3) }
            LabeledField("状態") {
                Picker("状態", selection: d.status) {
                    Text("受信箱").tag("inbox")
                    Text("アーカイブ").tag("archived")
                }
                .pickerStyle(.segmented).labelsHidden().frame(maxWidth: 240)
            }
            if item.isVideo {
                LabeledField("視聴") {
                    Picker("視聴", selection: Binding(get: { d.wrappedValue.watchState ?? "unwatched" }, set: { d.wrappedValue.watchState = $0 })) {
                        Text("未視聴").tag("unwatched")
                        Text("視聴済み").tag("watched")
                    }
                    .pickerStyle(.segmented).labelsHidden().frame(maxWidth: 240)
                }
            }
            LabeledField("タグ(カンマで区切る)") { TagsField(tags: d.tags) }
            LabeledField("コレクション") { collectionsMenu(d) }
            LabeledField("本文(Markdown)") {
                TextEditor(text: d.body)
                    .font(.system(.body, design: .monospaced))
                    .scrollContentBackground(.hidden)
                    .padding(8)
                    .frame(minHeight: 320)
                    .background(Lievre.surface, in: RoundedRectangle(cornerRadius: 6))
                    .overlay(RoundedRectangle(cornerRadius: 6).stroke(Lievre.border))
            }
        }
    }

    private func collectionsMenu(_ d: Binding<EditableItem>) -> some View {
        let all = model.flatCollections
        let selected = Set(d.wrappedValue.collections)
        return Menu {
            if all.isEmpty { Text("コレクションは無い") }
            ForEach(all) { c in
                Toggle(c.title, isOn: Binding(
                    get: { selected.contains(c.id) },
                    set: { on in
                        var cs = d.wrappedValue.collections
                        if on { if !cs.contains(c.id) { cs.append(c.id) } } else { cs.removeAll { $0 == c.id } }
                        d.wrappedValue.collections = cs
                    }))
            }
        } label: {
            Text(selected.isEmpty ? "なし" : all.filter { selected.contains($0.id) }.map(\.title).joined(separator: "、"))
        }
        .frame(maxWidth: 320, alignment: .leading)
    }

    @ToolbarContentBuilder private var toolbar: some ToolbarContent {
        ToolbarItemGroup {
            if editor.isEditing {
                Button("取り消し") { editor.cancelEdit() }.keyboardShortcut(.cancelAction)
                Button("保存") { Task { await model.mutate { await editor.save(root: model.root) } } }
                    .keyboardShortcut("s", modifiers: .command)
                    .disabled(!editor.isDirty || editor.isSaving)
            } else {
                Button("アーカイブ" + (item.status == "archived" ? "から戻す" : "する")) {
                    let next = item.status == "archived" ? "inbox" : "archived"
                    Task { await model.mutate { await editor.setStatus(root: model.root, to: next) } }
                }
                .disabled(loaded == nil || editor.isSaving)
                Button("編集") { editor.beginEdit() }
                    .keyboardShortcut("e", modifiers: .command)
                    .disabled(loaded == nil)
            }
        }
    }

    private func meta(_ k: String, _ v: String) -> some View {
        GridRow {
            Text(k).foregroundStyle(Lievre.subtle)
            Text(v).foregroundStyle(Lievre.text).textSelection(.enabled)
        }
    }
}

/// タグの入力欄。打っている途中の文字(末尾のカンマや空白)は、入力欄の側で持つ。
/// 空白はタグの一部として残す(`machine learning` のようなタグを割らない)。
struct TagsField: View {
    @Binding var tags: [String]
    @State private var text = ""
    @State private var started = false

    var body: some View {
        TextField("タグ", text: $text)
            .textFieldStyle(.roundedBorder)
            .onAppear { if !started { text = tags.joined(separator: ", "); started = true } }
            .onChange(of: text) { _, new in
                // 欄を開いただけなら、カンマの入ったタグを割らない
                guard new != tags.joined(separator: ", ") else { return }
                // 欄を開いただけで(文字を直していないのに)タグを書き換えない
                let parsed = EditableItem.parseTags(new)
                if parsed != tags { tags = parsed }
            }
    }
}

struct LabeledField<Content: View>: View {
    let label: String
    @ViewBuilder let content: Content
    init(_ label: String, @ViewBuilder content: () -> Content) { self.label = label; self.content = content() }
    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(label).font(.caption).foregroundStyle(Lievre.subtle)
            content
        }
    }
}

private struct NoticeBanner: View {
    let notice: ItemEditor.Notice

    var body: some View {
        let (text, color, soft): (String, Color, Color) = {
            switch notice {
            case .saved: return ("保存した", Lievre.success, Lievre.successSoft)
            case .merged: return ("保存した。ほかで変わっていた分は混ぜた", Lievre.success, Lievre.successSoft)
            case .conflict(let c): return ("本文を混ぜられなかった。手元の版を保存し、相手の版を \(c) に置いた", Lievre.warning, Lievre.warningSoft)
            case .failed(let m): return ("保存できなかった: \(m)", Lievre.danger, Lievre.dangerSoft)
            }
        }()
        Text(text)
            .font(.callout).foregroundStyle(color)
            .padding(.horizontal, 12).padding(.vertical, 8)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(soft, in: RoundedRectangle(cornerRadius: 6))
    }
}
