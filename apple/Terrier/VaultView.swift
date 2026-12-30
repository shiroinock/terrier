import SwiftUI
import TerrierKit

/// 保管庫の画面。閉じているあいだは、開けるための面だけを出す。
struct VaultView: View {
    @Bindable var vault: VaultModel
    let root: URL?

    var body: some View {
        Group {
            if vault.state == .open, let library = vault.library {
                VaultBrowser(vault: vault, library: library)
            } else {
                VaultGate(vault: vault)
            }
        }
        // NavigationSplitView は、右の面が求める最小の高さが窓を越えると、サイドバーごと上下にはみ出させる。
        // 中身がどんな高さを求めても、窓の高さに収める(収まらない分は下が切れ、上は必ず見える)
        .frame(maxWidth: .infinity, minHeight: 0, maxHeight: .infinity, alignment: .top)
        .background(Lievre.bg)
        .background(NoCapture())
        .navigationTitle("保管庫")
        .onAppear { vault.look(root: root) }
        // ほかの画面へ移ったら閉じる
        .onDisappear { vault.close() }
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.didBecomeActiveNotification)) { _ in
            Task { if vault.state == .open { await vault.reload() } else { vault.look(root: root) } }
        }
    }
}

/// この画面が出ているあいだ、窓を画面の取り込み・共有に写さないよう OS に頼む。
/// 新しい macOS では、取り込むアプリによっては効かないことがあるので、これだけに頼らない
private struct NoCapture: NSViewRepresentable {
    final class Probe: NSView {
        private weak var held: NSWindow?
        private var before = NSWindow.SharingType.readOnly
        override func viewWillMove(toWindow new: NSWindow?) {
            super.viewWillMove(toWindow: new)
            if let held { held.sharingType = before }
            held = new
            if let new { before = new.sharingType; new.sharingType = .none }
        }
    }
    func makeNSView(context: Context) -> Probe { Probe() }
    func updateNSView(_ v: Probe, context: Context) {}
}

/// 試験が、描いたあとの場所を測るための目印(見た目は無い)
struct Spot: NSViewRepresentable {
    let name: String
    func makeNSView(context: Context) -> NSView { let v = NSView(); v.identifier = .init(name); return v }
    func updateNSView(_ v: NSView, context: Context) {}
}

// MARK: 閉じている

private struct VaultGate: View {
    @Bindable var vault: VaultModel
    @State private var code = ""

    var body: some View {
        switch vault.state {
        case .none:
            Placeholder(icon: "lock.square", title: "保管庫はまだ無い", message: "nou の Vault の書き出しを、CLI の terrier nou vault で置き場に写すと、ここで開ける。") { trial }
        case .waiting:
            Placeholder(icon: "icloud.and.arrow.down", title: "iCloud から取り寄せている", message: "保管庫のファイルが、この Mac にまだ落ちてきていない。") {
                ProgressView().controlSize(.small)
            }
            .task { while !Task.isCancelled { try? await Task.sleep(for: .seconds(3)); vault.look(root: vault.root) } }
        case .damaged:
            Placeholder(icon: "exclamationmark.triangle", title: "保管庫を読めない", message: "保管庫のフォルダか、鍵を包んだファイル(key.json)が読めない。中身のファイルには触っていない。") {}
        case .closed, .opening, .open:
            VStack(spacing: 14) {
                Image(systemName: "lock.fill").font(.system(size: 34)).foregroundStyle(Lievre.accent)
                Text("保管庫は閉じている").font(.title2.weight(.semibold)).foregroundStyle(Lievre.text)
                if vault.state == .opening {
                    ProgressView().controlSize(.small)
                } else {
                    if vault.canUseTouchID {
                        Button { Task { await vault.openWithTouchID() } } label: { Label("Touch ID で開く", systemImage: "touchid") }
                            .buttonStyle(.borderedProminent)
                            // Recovery Key を入れかけているときの Return は、そちらに渡す
                            .keyboardShortcut(code.isEmpty ? .defaultAction : nil)
                    }
                    HStack {
                        SecureField("Recovery Key", text: $code).textFieldStyle(.roundedBorder).frame(width: 320).onSubmit(submit)
                        Button("開く", action: submit).disabled(code.isEmpty)
                    }
                    if !vault.canUseTouchID {
                        Text("一度開くと、次からは Touch ID で開ける。").font(.callout).foregroundStyle(Lievre.muted)
                    }
                    if let m = vault.message { Text(m).font(.callout).foregroundStyle(Lievre.danger).multilineTextAlignment(.center).frame(maxWidth: 420) }
                    if vault.otherVaults > 0 { Text("ほかに、いま読めない保管庫が \(vault.otherVaults) 個ある。").font(.callout).foregroundStyle(Lievre.warning) }
                    trial.padding(.top, 12)
                }
            }
            .padding(32)
            .background(Spot(name: "vault-gate"))
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .onDisappear { code = "" }
            .onChange(of: vault.closings) { _, _ in code = "" }   // 画面のロックなど
        }
    }

    private func submit() {
        let c = code
        code = ""   // 入れた文字を、画面に残さない
        Task { await vault.open(recovery: c) }
    }

    private var trial: some View {
        VStack(spacing: 4) {
            Button("Touch ID を作り物の鍵で試す") { Task { await vault.tryTouchID() } }.controlSize(.small).disabled(!vault.quick.isAvailable)
            Text(vault.trial ?? (vault.quick.isAvailable ? " " : "この Mac では、いま Touch ID を使えない")).font(.caption).foregroundStyle(Lievre.muted)
        }
    }
}

// MARK: 開いている

private struct VaultBrowser: View {
    @Bindable var vault: VaultModel
    let library: VaultLibrary

    var body: some View {
        VStack(spacing: 0) {
            VaultNotices(problems: vault.problems, unknown: library.unknown.count, untidy: vault.untidy, waitingToPurge: vault.waitingToPurge, message: vault.message).background(Spot(name: "vault-notices"))
            if let i = vault.imported { VaultSeal(vault: vault, imported: i).background(Spot(name: "vault-seal")) }
            HStack(spacing: 0) {
                VaultFolders(vault: vault, library: library).frame(width: 220).disabled(vault.draft != nil).background(Spot(name: "vault-folders"))
                Divider().overlay(Lievre.border)
                list.frame(width: 300).disabled(vault.draft != nil).background(Spot(name: "vault-list"))
                Divider().overlay(Lievre.border)
                detail.frame(maxWidth: .infinity, maxHeight: .infinity).background(Spot(name: "vault-detail"))
            }
        }
        .searchable(text: $vault.search, placement: .toolbar, prompt: "保管庫の中を探す")
        .toolbar { VaultToolbar(vault: vault) }
        .onChange(of: vault.search) { _, _ in vault.touch() }
        .onChange(of: vault.selection) { _, _ in vault.touch() }
    }

    private var list: some View {
        List(selection: $vault.selection) {
            ForEach(vault.shown) { e in
                HStack(alignment: .firstTextBaseline) {
                    Image(systemName: e.isFolder ? "folder" : e.url == nil ? "note.text" : "link").foregroundStyle(Lievre.subtle).frame(width: 16)
                    VStack(alignment: .leading, spacing: 3) {
                        Text(verbatim: e.title).lineLimit(2).foregroundStyle(Lievre.text)
                        HStack(spacing: 4) {
                            Text(DateText.short(e.created)).font(.caption).foregroundStyle(Lievre.subtle)
                            if vault.isArchived(e.id) { Chip(text: "アーカイブ") }
                            if e.hasOtherVersions { Chip(text: "版が 2 つ", tone: .warn) }
                            if !e.pictures.isEmpty { Label("\(e.pictures.count)", systemImage: "photo").font(.caption).foregroundStyle(Lievre.subtle) }
                        }
                    }
                }
                .padding(.vertical, 2)
                .tag(e.id)
            }
        }
        .scrollContentBackground(.hidden)
        .background(Lievre.surface)
        .overlay { if vault.shown.isEmpty { Text(vault.search.isEmpty ? "何も入っていない" : "見つからない").foregroundStyle(Lievre.muted) } }
    }

    @ViewBuilder private var detail: some View {
        if vault.draft != nil { VaultEditForm(vault: vault, library: library) } else if let e = vault.target { VaultDetail(vault: vault, library: library, entry: e).id(e.id) } else {
            Text("資料を選ぶ").font(.title3.weight(.semibold)).foregroundStyle(Lievre.muted)
        }
    }
}

private struct VaultFolders: View {
    @Bindable var vault: VaultModel
    let library: VaultLibrary

    /// 1 つのフォルダが 2 か所に入っていることがあるので、行は上からの道で見分ける
    private struct Node: Identifiable { let id: [String], title: String, children: [Node]? }
    @State private var row: [String]?

    private func node(_ id: String, above: [String] = []) -> Node {
        let below = (library.folders[id] ?? []).filter { !above.contains($0) && $0 != id }
        return Node(id: above + [id], title: library.entries[id]?.title ?? "", children: below.isEmpty ? nil : below.map { node($0, above: above + [id]) })
    }

    /// 選んでいる行。ほかから移ってきたら、そのフォルダの、いちばん上の道を選んだことにする
    private var current: [String]? {
        guard vault.search.isEmpty, vault.tag == nil else { return nil }
        guard let f = vault.folder else { return [] }
        if let row, row.last == f { return row }
        var path = [f], seen: Set<String> = [f]
        while let up = library.folderParents[path[0]]?.first(where: { !seen.contains($0) }), !library.roots.contains(path[0]) { path.insert(up, at: 0); seen.insert(up) }
        return path
    }

    var body: some View {
        List(selection: Binding(get: { current }, set: { v in guard let v else { return }; row = v; vault.search = ""; vault.tag = nil; vault.folder = v.last })) {
            Section("フォルダ") {
                OutlineGroup(library.roots.map { node($0) }, children: \.children) { n in
                    Label { Text(verbatim: n.title) } icon: { Image(systemName: "folder") }.tag(n.id)
                }
                Label("フォルダの外", systemImage: "tray").tag([String]())
            }
            let tags = library.tags.sorted { $0.key.localizedStandardCompare($1.key) == .orderedAscending }
            if !tags.isEmpty {
                Section("タグ") {
                    ForEach(tags, id: \.key) { t in
                        Button { vault.tag = t.key } label: {
                            HStack { Label { Text(verbatim: t.key) } icon: { Image(systemName: "tag") }; Spacer(); Text("\(t.value)").font(.caption).foregroundStyle(Lievre.subtle) }.contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .listRowBackground(vault.tag == t.key ? RoundedRectangle(cornerRadius: 6).fill(Lievre.selected) : nil)
                    }
                }
            }
        }
        .scrollContentBackground(.hidden)
        .background(Lievre.surface)
    }
}

private struct VaultDetail: View {
    let vault: VaultModel
    let library: VaultLibrary
    let entry: VaultLibrary.Entry

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                Text(verbatim: entry.title).font(.title2.weight(.semibold)).foregroundStyle(Lievre.text).textSelection(.enabled)
                if entry.isFolder, vault.folder != entry.id { Button { vault.go(to: entry.id) } label: { Label("このフォルダを開く", systemImage: "folder") } }
                if let u = entry.url {
                    if let link = URL(string: u), ["http", "https"].contains(link.scheme?.lowercased()) { Link(destination: link) { Text(verbatim: u).lineLimit(2) }.font(.callout).help("ブラウザで開く(ブラウザの履歴に残る)") } else { Text(verbatim: u).font(.callout).textSelection(.enabled) }
                }
                if !entry.tags.isEmpty { HStack(spacing: 4) { ForEach(entry.tags, id: \.self) { Chip(text: $0, tone: .accent) } } }
                if let c = library.choices[entry.id] { VaultChoices(vault: vault, entry: entry, choices: c) }
                ForEach(entry.pictures, id: \.id) { VaultPicture(vault: vault, item: entry.id, picture: $0) }
                if !entry.markdown.isEmpty { MarkdownView(markdown: entry.markdown) }
                related("入っているフォルダ", library.parents[entry.id] ?? [])
                related("本文で指している資料", library.references[entry.id] ?? [])
                related("この資料を指している資料", library.references.filter { $0.value.contains(entry.id) }.map(\.key).sorted())
                Divider()
                Text("作成 \(DateText.short(entry.created)) ・ 更新 \(DateText.short(entry.updated))").font(.caption).foregroundStyle(Lievre.subtle)
            }
            .padding(24)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
    }

    @ViewBuilder private func related(_ title: String, _ ids: [String]) -> some View {
        if !ids.isEmpty {
            VStack(alignment: .leading, spacing: 4) {
                Text(title).font(.caption).foregroundStyle(Lievre.subtle)
                ForEach(ids, id: \.self) { id in
                    Button { vault.go(to: id) } label: { Text(verbatim: library.entries[id]?.title ?? "") }.buttonStyle(.link)
                }
            }
        }
    }
}

private struct VaultToolbar: ToolbarContent {
    let vault: VaultModel
    private enum Ask: Identifiable { case delete(VaultLibrary.Entry), takeOut(VaultLibrary.Entry), purge, discard; var id: Int { switch self { case .delete: 0; case .takeOut: 1; case .purge: 2; case .discard: 3 } } }
    @State private var ask: Ask?

    var body: some ToolbarContent {
        ToolbarItemGroup {
            if vault.draft != nil {
                Button("取り消し") { if vault.isDirty { ask = .discard } else { vault.cancelEdit() } }.keyboardShortcut(.cancelAction).disabled(vault.busy)
                Button("保存") { Task { await vault.save() } }.keyboardShortcut("s", modifiers: .command).disabled(!vault.isDirty || vault.busy || vault.loadingPictures)
            } else {
                Menu {
                    Button("メモ・リンク") { vault.add(folder: false) }
                    Button("フォルダ") { vault.add(folder: true) }
                } label: { Label("足す", systemImage: "plus") }
                    .disabled(!vault.canEdit).help(vault.imported == nil ? "いまのフォルダに足す" : "取り込みを確定すると足せる")
                Button("編集") { if let e = vault.target { Task { await vault.edit(e.id) } } }
                    .keyboardShortcut("e", modifiers: .command).disabled(!vault.canEdit || vault.target == nil || vault.target?.hasOtherVersions == true)
                Menu {
                    Button("保管庫の外に出す…") { ask = vault.target.map(Ask.takeOut) }.disabled(vault.target == nil || vault.target?.isFolder == true || vault.target?.hasOtherVersions == true)
                    Button("消す…") { ask = vault.target.map(Ask.delete) }.disabled(vault.target == nil)
                    Divider()
                    Button("前の版と消したものを捨てる…") { ask = .purge }
                } label: { Label("ほかの操作", systemImage: "ellipsis.circle") }.disabled(!vault.canEdit)
            }
            Button { vault.closeByPerson() } label: { Label("閉じる", systemImage: "lock") }.help("保管庫を閉じる(書きかけは、暗号化して控える)")
                .confirmationDialog(title, isPresented: Binding(get: { ask != nil }, set: { if !$0 { ask = nil } }), presenting: ask) { a in
                    switch a {
                    case .delete(let e): Button("消す", role: .destructive) { Task { await vault.delete(e) } }
                    case .takeOut(let e): Button("暗号を外して、外に出す", role: .destructive) { Task { await vault.takeOut(e) } }
                    case .discard: Button("書きかけを捨てる", role: .destructive) { vault.cancelEdit() }
                    case .purge: Button("捨てる", role: .destructive) { Task { await vault.purge() } }
                    }
                    Button("やめる", role: .cancel) {}
                } message: { Text(Self.message($0)) }
        }
    }

    private var title: String {
        switch ask {
        case .delete(let e): "「\(e.title)」を消す?"
        case .takeOut(let e): "「\(e.title)」を、保管庫の外に出す?"
        case .discard: "書きかけを捨てる?"
        case .purge, nil: "前の版と、消したものを捨てる?"
        }
    }

    private static func message(_ a: Ask) -> String {
        switch a {
        case .delete: "一覧から消える。暗号文は置き場に残り、鍵があれば読める。無くすには、あとで「前の版と消したものを捨てる」を選ぶ。"
        case .takeOut(let e): "題・URL・本文・タグ・画像が、暗号化しないファイルとして置き場に書かれる。AI からも、置き場を読めるほかのアプリからも読め、iCloud にもそのまま上がる。"
            + (e.markdown.contains("nou://item/") ? "本文の中の、ほかの資料へのリンクの文字も、そのまま出る。" : "") + "保管庫からは消える。フォルダの名前は出さない。"
        case .discard: "保存していない直しが無くなる。"
        case .purge: "直す前の版と、消した資料・画像の暗号文を、置き場から消す。この操作は戻せない。iCloud の「最近削除した項目」や、バックアップには残ることがある。nou と、~/nou-export の書き出しには触らない。"
        }
    }
}

/// 同時に直された版から、人が 1 つを選ぶ
private struct VaultChoices: View {
    let vault: VaultModel
    let entry: VaultLibrary.Entry
    let choices: [VaultLibrary.Choice]

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("別の Mac でも、同時に直された。どちらにするかを選ぶ").font(.headline).foregroundStyle(Lievre.warning)
            ForEach(choices) { c in
                HStack(alignment: .top) {
                    DisclosureGroup {
                        if let e = c.entry {
                            VStack(alignment: .leading, spacing: 6) {
                                if let u = e.url { Text(verbatim: u) }
                                if !e.tags.isEmpty { Text(verbatim: "タグ: " + e.tags.joined(separator: "、")) }
                                if !e.pictures.isEmpty { Text(verbatim: "画像: " + e.pictures.map(\.filename).joined(separator: "、")) }
                                Text(verbatim: e.markdown)
                            }
                            .font(.callout).foregroundStyle(Lievre.text).textSelection(.enabled).frame(maxWidth: .infinity, alignment: .leading).padding(.top, 4)
                        }
                    } label: { Text(verbatim: "\(DateText.short(c.at)) ・ \(c.entry.map { $0.title } ?? "消した")").foregroundStyle(Lievre.text) }
                    Button("この版にする") { Task { await vault.choose(c, of: entry) } }.disabled(!vault.canEdit)
                }
            }
            Text("選ばなかった版の暗号文は、「前の版と消したものを捨てる」まで残る。").font(.caption).foregroundStyle(Lievre.muted)
        }
        .padding(12).background(Lievre.warningSoft, in: RoundedRectangle(cornerRadius: 8))
    }
}

private struct VaultEditForm: View {
    @Bindable var vault: VaultModel
    let library: VaultLibrary
    @State private var picking = false

    var body: some View {
        if let draft = vault.draft {
            let d = Binding(get: { vault.draft ?? draft }, set: { if vault.draft != nil { vault.draft = $0 } })
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    Text(draft.isNew ? (draft.isFolder ? "フォルダを足す" : "資料を足す") : "直す").font(.headline).foregroundStyle(Lievre.muted)
                    LabeledField("題") { TextField("題", text: d.title).textFieldStyle(.roundedBorder).font(.title3) }
                    LabeledField("URL") { TextField("URL", text: d.url).textFieldStyle(.roundedBorder) }
                    LabeledField("入れるフォルダ") { folders(d) }
                    LabeledField("タグ(カンマで区切る)") { TagsField(tags: d.tags) }
                    LabeledField("本文(Markdown)") {
                        TextEditor(text: d.markdown).font(.system(.body, design: .monospaced)).scrollContentBackground(.hidden).padding(8).frame(minHeight: 260)
                            .background(Lievre.surface, in: RoundedRectangle(cornerRadius: 6)).overlay(RoundedRectangle(cornerRadius: 6).stroke(Lievre.border))
                    }
                    LabeledField("画像") {
                        VStack(alignment: .leading, spacing: 6) {
                            ForEach(draft.pictures, id: \.id) { p in row(p.filename) { d.wrappedValue.pictures.removeAll { $0.id == p.id } } }
                            ForEach(draft.added) { p in row(p.filename + "(足す)") { d.wrappedValue.added.removeAll { $0.id == p.id } } }
                            Button("画像を選ぶ…") { picking = true }.disabled(vault.loadingPictures)
                            if vault.loadingPictures { ProgressView().controlSize(.small) }
                            Text("足した画像は暗号化して写す。元のファイルは、そのまま残る。").font(.caption).foregroundStyle(Lievre.muted)
                        }
                    }
                }
                .padding(24).frame(maxWidth: .infinity, alignment: .leading)
                .disabled(vault.busy)
            }
            .id(draft.token)
            .fileImporter(isPresented: $picking, allowedContentTypes: [.image], allowsMultipleSelection: true) { r in
                if case .success(let urls) = r { Task { await vault.addPictures(urls) } }
            }
        }
    }

    private func row(_ name: String, remove: @escaping () -> Void) -> some View {
        HStack { Image(systemName: "photo").foregroundStyle(Lievre.subtle); Text(verbatim: name).lineLimit(1); Button("外す", action: remove).controlSize(.small) }
    }

    private func folders(_ d: Binding<VaultDraft>) -> some View {
        // 自分とその下には入れられない(もう入っているものは、外せるように出す)
        let under = library.under(d.wrappedValue.id)
        let all = library.entries.values.filter { $0.isFolder && (!under.contains($0.id) || d.wrappedValue.folders.contains($0.id)) }.sorted { ($0.title, $0.id) < ($1.title, $1.id) }
        let chosen = d.wrappedValue.folders.compactMap { library.entries[$0]?.title }
        return Menu {
            ForEach(all) { f in
                Toggle(isOn: Binding(get: { d.wrappedValue.folders.contains(f.id) }, set: { on in
                    d.wrappedValue.folders.removeAll { $0 == f.id }
                    if on { d.wrappedValue.folders.append(f.id) }
                })) { Text(verbatim: f.title) }
            }
        } label: { Text(verbatim: chosen.isEmpty ? "なし" : chosen.joined(separator: "、")) }
        .frame(maxWidth: 320, alignment: .leading)
    }
}

private struct VaultPicture: View {
    let vault: VaultModel
    let item: String
    let picture: VaultLibrary.Picture
    @State private var image: NSImage?
    @State private var failed = false

    var body: some View {
        Group {
            if let image {
                Image(nsImage: image).resizable().aspectRatio(contentMode: .fit).frame(maxWidth: image.size.width, maxHeight: 640, alignment: .leading)
            } else {
                HStack { if failed { Image(systemName: "photo"); Text("画像がまだ無いか、開けない") } else { ProgressView().controlSize(.small) } }
                    .foregroundStyle(Lievre.muted).frame(maxWidth: .infinity, minHeight: 80).background(Lievre.surfaceSunken, in: RoundedRectangle(cornerRadius: 8))
            }
        }
        .accessibilityLabel(picture.filename)
        // 読み直したら、開けなかった画像をもう一度試す
        .task(id: vault.revision) {
            guard image == nil else { return }
            while !Task.isCancelled {
                image = await vault.picture(picture, of: item)
                failed = image == nil
                if image != nil { return }
                try? await Task.sleep(for: .seconds(4))   // iCloud から落ちてくるのを待つ
            }
        }
        .onDisappear { image = nil }
    }
}

/// 取り込みの確定。写したものがそろっているかを、数で見せて、人が決める
private struct VaultSeal: View {
    let vault: VaultModel
    let imported: VaultStore.Imported
    /// 押したときに見えていた数。確かめているあいだに変わったら、確定しない
    @State private var asked: VaultStore.Imported?

    /// 帯にも、押したあとの確かめにも、同じことを書く
    private static let effects = "確定すると、写したままのファイル(import.vault)を terrier の形式に作り直して置き換え、nou で消した資料の暗号文を捨てる。そのあと、足す・直す・消すができるようになる。アプリから元には戻せない。~/nou-export の書き出しと、nou のデータは残る。"

    var body: some View {
        HStack(alignment: .top, spacing: 16) {
            VStack(alignment: .leading, spacing: 6) {
                Text("nou から写したもの(取り込みは、まだ確定していない)").font(.headline).foregroundStyle(Lievre.text)
                Grid(alignment: .leading, horizontalSpacing: 16, verticalSpacing: 2) {
                    row("記録", "\(imported.records) 件(うち消した印 \(imported.tombstones) 件)", "\(imported.opened) 件を開けた", imported.opened == imported.records)
                    row("画像", "\(imported.pictures) 枚", "\(imported.present) 枚がそろっている", imported.present == imported.pictures)
                }
                Text(vault.canSeal
                    ? "左の数が terrier nou vault の出した数と同じか、中身がひととおり見えるかを確かめる。" + Self.effects
                    : "数がそろうまで、取り込みを確定できない。眺めることはできる。")
                    .font(.callout).foregroundStyle(Lievre.muted).lineLimit(9)   // 高さに上限を置く。fixedSize だと、狭い幅で測られたときに 1 文字ずつ折り返した高さを求める
            }
            Spacer(minLength: 0)
            Button("中身を確かめた。取り込みを確定する") { asked = imported }.disabled(!vault.canSeal || vault.sealing)
                .confirmationDialog("取り込みを確定する?", isPresented: Binding(get: { asked != nil }, set: { if !$0 { asked = nil } }), presenting: asked) { a in
                    Button("確定する") { Task { await vault.seal(a) } }
                    Button("やめる", role: .cancel) {}
                } message: { Text("記録 \($0.records) 件・画像 \($0.pictures) 枚。" + Self.effects) }
        }
        .padding(16)
        .background(Lievre.accentSoft)
    }

    private func row(_ what: String, _ all: String, _ now: String, _ ok: Bool) -> some View {
        GridRow {
            Text(what).foregroundStyle(Lievre.muted)
            Text(all).foregroundStyle(Lievre.text).monospacedDigit()
            Label(now, systemImage: ok ? "checkmark.circle" : "exclamationmark.triangle").foregroundStyle(ok ? Lievre.success : Lievre.danger).monospacedDigit()
        }
        .font(.callout)
    }
}

/// 足りないもの・読めないものを、黙っていない
private struct VaultNotices: View {
    let problems: VaultStore.Problems
    let unknown: Int
    let untidy, waitingToPurge: Bool
    let message: String?

    private var lines: [String] {
        let p = problems
        var out: [String] = []
        if !p.waiting.isEmpty { out.append("iCloud からまだ落ちてきていない変更が \(p.waiting.count) 個ある。古い版を出しているかもしれない。") }
        else if !p.missing.isEmpty { out.append("届いていない変更が \(p.missing.count) 個ある。古い版を出しているかもしれない。") }
        if !p.unreadable.isEmpty { out.append("いま読めないファイルが \(p.unreadable.count) 個ある。") }
        if !p.damagedFiles.isEmpty { out.append("壊れているファイルが \(p.damagedFiles.count) 個ある。") }
        if !p.damagedRecords.isEmpty { out.append("暗号の合わない記録が \(p.damagedRecords.count) 件ある。") }
        if !p.missingBlobs.isEmpty { out.append("見当たらない画像が \(p.missingBlobs.count) 枚ある。") }
        if unknown > 0 { out.append("形の分からない記録が \(unknown) 件ある(消していない)。") }
        if waitingToPurge { out.append("前の版と消したものは、詰め直した束が iCloud に上がったあと、次に読み直したときに捨てる。") }
        if untidy { out.append("要らなくなったファイルを片付けられなかった(置き場に書けないなど)。眺めることはできる。次に開いたときに、また試す。") }
        if let message { out.append(message) }
        return out
    }

    var body: some View {
        if !lines.isEmpty {
            VStack(alignment: .leading, spacing: 2) { ForEach(lines, id: \.self) { Text($0).lineLimit(3) } }
                .font(.callout).foregroundStyle(Lievre.warning).padding(.horizontal, 16).padding(.vertical, 8)
                .frame(maxWidth: .infinity, alignment: .leading).background(Lievre.warningSoft)
        }
    }
}
