import AppKit
import SwiftUI
import TerrierKit

/// 衝突の画面。左に片付けるもの、右に版を並べて、残す版を選ぶ(設計 §5.3)。
struct ConflictsView: View {
    @Bindable var model: LibraryModel
    private var status: StatusModel { model.status }

    var body: some View {
        HStack(spacing: 0) {
            list.frame(width: 300)
            Divider().overlay(Lievre.border)
            detail.frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        .background(Lievre.bg)
        .navigationTitle("衝突")
    }

    private var selection: Binding<StatusModel.Entry?> {
        Binding(get: { status.selection }, set: { e in Task { await status.select(e, root: model.root) } })
    }

    private var list: some View {
        let dups = status.visibleRows.filter { $0.kind == "duplicate-id" }
        let broken = status.visibleRows.filter { $0.kind != "duplicate-id" }
        return List(selection: selection) {
            if status.conflictCount == 0 {
                Text("片付けるものはない").foregroundStyle(Lievre.muted)
            }
            if !status.copies.isEmpty {
                Section("混ぜられなかった版") {
                    ForEach(status.copies) { c in
                        VStack(alignment: .leading, spacing: 2) {
                            Text(c.title).lineLimit(1)
                            Text(c.modified.map { DateText.short(ItemStore.iso($0)) } ?? "").font(.caption).foregroundStyle(Lievre.subtle)
                        }
                        .tag(StatusModel.Entry.copy(c.path))
                        .listRowBackground(rowBackground(.copy(c.path)))
                    }
                }
            }
            if !dups.isEmpty {
                Section("同じ id のファイル") {
                    ForEach(dups) { r in
                        VStack(alignment: .leading, spacing: 2) {
                            Text(r.itemID ?? "(id なし)").lineLimit(1).font(.system(.body, design: .monospaced))
                            Text("\(r.paths.split(separator: "\n").count) 個").font(.caption).foregroundStyle(Lievre.subtle)
                        }
                        .tag(StatusModel.Entry.row(r.id))
                        .listRowBackground(rowBackground(.row(r.id)))
                    }
                }
            }
            if !broken.isEmpty {
                Section("読めないファイル") {
                    ForEach(broken) { r in
                        Text(r.paths).lineLimit(1).truncationMode(.middle).tag(StatusModel.Entry.row(r.id))
                            .listRowBackground(rowBackground(.row(r.id)))
                    }
                }
            }
        }
        .scrollContentBackground(.hidden)
        .background(Lievre.surface)
    }

    /// 置き場を握ってから非同期に動かす(押している間に置き場が外れても落ちない)
    private func act(_ f: @escaping (URL) async -> Void) {
        guard let root = model.root else { return }
        Task { await f(root) }
    }

    private func rowBackground(_ e: StatusModel.Entry) -> some View {
        RoundedRectangle(cornerRadius: 6).fill(status.selection == e ? Lievre.selected : Color.clear).padding(.horizontal, 4)
    }

    @ViewBuilder
    private var detail: some View {
        VStack(alignment: .leading, spacing: 12) {
            if let e = status.queryError { Banner(message: .init(text: e, isError: true)) }
            if let m = status.message { Banner(message: m) }
            switch status.selection {
            case nil:
                Placeholder(icon: "arrow.triangle.merge", title: "衝突を選ぶ",
                            message: "左から選ぶと、版を並べて見られる。使わない版は消さずに conflicts/resolved/ に置く(コピーを捨てるときだけごみ箱)。") { EmptyView() }
            case .row(let id):
                if let r = status.rows.first(where: { $0.id == id }) { rowDetail(r) }
            case .copy(let p):
                if let c = status.copies.first(where: { $0.path == p }) { copyDetail(c) }
            }
        }
        .padding(16)
    }

    // MARK: 同じ id

    private func rowDetail(_ r: ConflictRow) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            Text(r.kind == "duplicate-id" ? "同じ id のファイルが複数ある" : r.kind == "parse-error" ? "frontmatter が読めないファイル" : "衝突(\(r.kind))").font(.title3.weight(.semibold)).foregroundStyle(Lievre.text)
            if r.kind == "duplicate-id" {
                Text("iCloud や AI が別ファイルを作ったとき。残す版を選ぶと、ほかは conflicts/resolved/ に置く。「混ぜる」は、新しい版を残してタグとコレクションを足す。")
                    .font(.callout).foregroundStyle(Lievre.muted)
                sidesView { side in
                    Button("この版を残す") {
                        act { await status.resolveDuplicate(root: $0, rowID: r.id, keep: side.path, mergeMeta: false) }
                    }
                }
                HStack {
                    Spacer()
                    Button("混ぜる(新しい版を残し、タグとコレクションを足す)") {
                        if let keep = newest(status.sides) {
                            act { await status.resolveDuplicate(root: $0, rowID: r.id, keep: keep, mergeMeta: true) }
                        }
                    }
                    .disabled(status.sides.count < 2 || newest(status.sides) == nil || status.busy)
                }
            } else {
                Text(r.detail).font(.callout).foregroundStyle(Lievre.danger).textSelection(.enabled)
                Text(r.paths).font(.system(.caption, design: .monospaced)).foregroundStyle(Lievre.subtle).textSelection(.enabled)
                Text(r.kind == "parse-error" ? "このファイルは手で直す(frontmatter の書き方を見直す)。" : "この種類の衝突は、ここでは片付けられない。").font(.callout).foregroundStyle(Lievre.muted)
                Button("Finder で表示") { reveal(r.paths) }
                Spacer()
            }
        }
    }

    /// 一番新しい `updated` を持つ版(読めなければ先頭)
    private func newest(_ sides: [StatusModel.Side]) -> String? {
        let ok = sides.filter { $0.item != nil }
        // 同じ更新日時なら、先に並んでいる方(`max` は同点で後ろを返すので、自分で選ぶ)
        var best: (path: String, date: Date)?
        for side in ok {
            let d = DateText.parse(side.item?.updated ?? "") ?? .distantPast
            if best == nil || d > best!.date { best = (side.path, d) }
        }
        return best?.path
    }

    // MARK: 混ぜられなかった版

    private func copyDetail(_ c: ConflictCopy) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("本文を混ぜられなかった").font(.title3.weight(.semibold)).foregroundStyle(Lievre.text)
            Text("保存のとき、手元と相手が同じ所を変えていた。手元の版は保存してある。どちらを使うか選ぶ。")
                .font(.callout).foregroundStyle(Lievre.muted)
            sidesView { side in
                if side.label == "手元の版" {
                    Button("手元の版を残す") { act { await status.discardCopy(root: $0, copy: c.path) } }
                } else if status.sides.first(where: { $0.label == "手元の版" })?.item != nil {
                    Button("相手の版にする") { act { await status.adoptCopy(root: $0, copy: c.path) } }
                } else if status.sides.contains(where: { $0.label == "手元の版" }) {
                    // 手元のファイルが読めない。唯一読める相手の版を、うっかり捨てさせない
                    Text("手元のファイルが読めない。先に手元のファイルを直す。").font(.caption).foregroundStyle(Lievre.danger)
                } else {
                    Button("このコピーを捨てる") { act { await status.discardCopy(root: $0, copy: c.path) } }
                }
            }
        }
    }

    // MARK: 版の並び

    private func sidesView<Actions: View>(@ViewBuilder actions: @escaping (StatusModel.Side) -> Actions) -> some View {
        Group {
            if status.loadingSides && status.sides.isEmpty {
                ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                HStack(alignment: .top, spacing: 12) {
                    ForEach(status.sides) { side in SideCard(side: side) { actions(side).disabled(status.busy || side.item == nil && side.label != "相手の版") } }
                }
            }
        }
    }

    private func reveal(_ rel: String) {
        guard let root = model.root else { return }
        NSWorkspace.shared.activateFileViewerSelecting([root.appendingPathComponent(rel)])
    }
}

private struct SideCard<Actions: View>: View {
    let side: StatusModel.Side
    @ViewBuilder let actions: Actions

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(side.label).font(.caption.weight(.semibold)).foregroundStyle(Lievre.accent)
            Text(side.path).font(.system(.caption2, design: .monospaced)).foregroundStyle(Lievre.subtle)
                .lineLimit(2).truncationMode(.middle).textSelection(.enabled)
            if let e = side.error {
                Text("読めない: \(e)").font(.callout).foregroundStyle(Lievre.danger)
            } else if let it = side.item {
                Text(it.title).font(.headline).foregroundStyle(Lievre.text)
                HStack(spacing: 6) {
                    Chip(text: it.status, tone: .plain)
                    if let u = it.updated { Chip(text: "更新 " + DateText.short(u), tone: .plain) }
                }
                if !it.tags.isEmpty {
                    Text(it.tags.map { "#\($0)" }.joined(separator: " ")).font(.caption).foregroundStyle(Lievre.muted)
                }
                Divider().overlay(Lievre.border)
                ScrollView {
                    Text(it.body.isEmpty ? "(本文なし)" : it.body)
                        .font(.system(.callout, design: .monospaced)).foregroundStyle(Lievre.text)
                        .frame(maxWidth: .infinity, alignment: .leading).textSelection(.enabled)
                }
                .frame(maxHeight: .infinity)
            }
            actions
        }
        .padding(12)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .background(Lievre.surface, in: RoundedRectangle(cornerRadius: 8))
        .overlay(RoundedRectangle(cornerRadius: 8).stroke(Lievre.border))
    }
}

struct Banner: View {
    let message: StatusModel.Message

    var body: some View {
        Text(message.text)
            .font(.callout).foregroundStyle(message.isError ? Lievre.danger : Lievre.success)
            .padding(.horizontal, 12).padding(.vertical, 8)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(message.isError ? Lievre.dangerSoft : Lievre.successSoft, in: RoundedRectangle(cornerRadius: 6))
    }
}
