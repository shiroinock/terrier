import AppKit
import SwiftUI
import TerrierKit

/// 取り込みの状況の画面(設計 §4.2・§4.4)。最後に流れた時刻、今回の結果、受付箱、本文を取れなかった資料。
struct IngestView: View {
    @Bindable var model: LibraryModel
    private var status: StatusModel { model.status }
    /// 索引から読む失敗の上限(`LibraryIndex.captureFailed` の既定)
    private static let failureLimit = 100

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 20) {
                Text("取り込み").font(.title2.weight(.semibold)).foregroundStyle(Lievre.text)
                if let e = status.queryError { Banner(message: .init(text: e, isError: true)) }
                if let m = model.manifest {
                    lastRun(m)
                    if let x = m.x, x.connected { xSync(x) }
                    inbox
                    failures
                    index(m)
                }
            }
            .padding(24)
            .frame(maxWidth: 760, alignment: .leading)
            .frame(maxWidth: .infinity, alignment: .center)
        }
        .background(Lievre.bg)
        .navigationTitle("取り込み")
    }

    private func lastRun(_ m: Manifest) -> some View {
        Card(title: "直近の取り込み") {
            if let ing = m.ingest, let at = ing.lastRun {
                Text(DateText.parse(at).map { Self.relative($0) } ?? at).font(.title3).foregroundStyle(Lievre.text)
                Text(at).font(.caption).foregroundStyle(Lievre.subtle)
                Grid(alignment: .leading, horizontalSpacing: 24, verticalSpacing: 6) {
                    GridRow { stat("新しく作った", ing.created); stat("取り込み済みと統合", ing.merged); stat("本文を取れた", ing.captured) }
                    GridRow {
                        stat("受付箱で読めなかった", ing.inboxFailed, bad: true)
                        stat("本文の取得に失敗(今回)", ing.captureFailedThisRun, bad: true)
                        stat("本文の取得に失敗(合計)", ing.captureFailedTotal, bad: true)
                    }
                }
            } else {
                Text("まだ流れていない").foregroundStyle(Lievre.warning)
                Text("Mac で terrier ingest を流す(launchd の設定は README)。").font(.callout).foregroundStyle(Lievre.muted)
            }
        }
    }

    private func xSync(_ x: Manifest.XSync) -> some View {
        Card(title: "X ブックマークの同期") {
            let failing = (x.consecutiveFailures ?? 0) > 0
            if let at = x.lastSuccess, let date = DateText.parse(at) {
                Text("最後に成功した同期　\(Self.relative(date))").font(.title3).foregroundStyle(Lievre.text)
                Text(at).font(.caption).foregroundStyle(Lievre.subtle)
            } else {
                Text("最後に成功した同期　\(x.lastSuccess ?? "記録なし")").foregroundStyle(Lievre.text)
            }
            Text("連続失敗　\(x.consecutiveFailures.map { "\($0) 回" } ?? "記録なし")")
                .foregroundStyle(failing ? Lievre.danger : Lievre.text)
            Text("最後のエラー　\(StatusModel.syncError(x) ?? "記録なし")")
                .font(.callout).foregroundStyle(failing ? Lievre.danger : Lievre.muted)
        }
    }

    private var inbox: some View {
        Card(title: "受付箱") {
            if let i = status.inbox {
                Text("取り込み待ち \(i.pending) 件").foregroundStyle(Lievre.text)
                if i.failed.isEmpty {
                    Text("読めなかったファイルはない").font(.callout).foregroundStyle(Lievre.muted)
                } else {
                    Text("読めなくて inbox/failed/ に寄せたファイル \(i.failed.count) 件").foregroundStyle(Lievre.danger)
                    ForEach(i.failed.prefix(20), id: \.self) { n in
                        Text(n).font(.system(.caption, design: .monospaced)).foregroundStyle(Lievre.subtle).textSelection(.enabled)
                    }
                    if i.failed.count > 20 { Text("ほか \(i.failed.count - 20) 件").font(.caption).foregroundStyle(Lievre.subtle) }
                    Button("Finder で表示") { revealFailedInbox() }
                }
            } else if status.queryError != nil {
                Text("読めなかった(上の理由)").font(.callout).foregroundStyle(Lievre.muted)
            } else {
                ProgressView()
            }
        }
    }

    private var failures: some View {
        Card(title: "本文を取れなかった資料") {
            if status.failures.isEmpty {
                Text("ない").foregroundStyle(Lievre.muted)
            } else {
                let targets = status.failures.filter { $0.canRetryPDF && !$0.pdfRetryPending }
                if status.failures.contains(where: { $0.canRetryPDF }) {
                    ViewThatFits(in: .horizontal) {
                        HStack {
                            retryControls(targets)
                        }
                        VStack(alignment: .leading) {
                            retryControls(targets)
                        }
                    }
                }
                if let error = status.pdfError { Text(error).foregroundStyle(Lievre.danger) }
                if status.failures.contains(where: { !$0.canRetryPDF }) {
                    Text("取り直しは 3 回まで(5 分 → 1 時間 → 1 日)。「取り直し待ち」は、時間が来れば取り込みが自動でやり直す。「あきらめた」は、手で流すなら下のコマンド。")
                        .font(.callout).foregroundStyle(Lievre.muted)
                }
                ForEach(status.failures) { f in
                    VStack(alignment: .leading, spacing: 3) {
                        Text(f.title.isEmpty ? f.id : f.title).foregroundStyle(Lievre.text).lineLimit(1)
                        if let u = f.url { Text(u).font(.caption).foregroundStyle(Lievre.subtle).lineLimit(1).truncationMode(.middle) }
                        Text(f.error.isEmpty ? "(エラーの文は読めなかった)" : f.error).font(.caption).foregroundStyle(Lievre.danger).textSelection(.enabled)
                        HStack(spacing: 8) {
                            if let n = f.attempts { Chip(text: "\(n) 回試した", tone: .bad) }
                            if f.canRetryPDF {
                                Chip(text: f.pdfRetryPending ? "取り直し待ち" : "PDF に対応しました", tone: f.pdfRetryPending ? .warn : .accent)
                            } else {
                                Chip(text: f.gaveUp ? "あきらめた" : "取り直し待ち", tone: f.gaveUp ? .bad : .warn)
                            }
                            if let at = f.at { Chip(text: DateText.short(at), tone: .plain) }
                            Spacer()
                            if f.canRetryPDF {
                                if !f.pdfRetryPending { retryButton("この PDF を取り直す", [f]).controlSize(.small) }
                            } else if f.gaveUp, let cmd = f.command {
                                Button("コマンドをコピー") { copy(cmd) }.controlSize(.small)
                            }
                        }
                    }
                    .padding(.vertical, 4)
                    Divider().overlay(Lievre.border)
                }
                if model.counts.captureFailed > Self.failureLimit {
                    Text("新しい \(Self.failureLimit) 件までを出している(全部で \(model.counts.captureFailed) 件)").font(.caption).foregroundStyle(Lievre.subtle)
                }
            }
        }
    }

    @ViewBuilder
    private func retryControls(_ targets: [CaptureFailure]) -> some View {
        if targets.isEmpty {
            Text("次の取り込みで PDF を取り直します。").foregroundStyle(Lievre.muted)
        } else {
            Text("以前は取得できなかった PDF を取り直せます。").foregroundStyle(Lievre.muted)
            retryButton("PDF \(targets.count) 件を取り直す", targets)
        }
    }

    private func retryButton(_ title: String, _ targets: [CaptureFailure]) -> some View {
        Button(title) {
            guard let root = model.root else { return }
            Task { await status.requestPDFs(targets, root: root) }
        }
        .disabled(status.requestingPDF || model.root == nil)
    }

    private func index(_ m: Manifest) -> some View {
        Card(title: "索引") {
            Text("世代 \(m.generation)").foregroundStyle(Lievre.text)
            Text("作った時刻 \(DateText.parse(m.builtAt).map { Self.relative($0) } ?? m.builtAt)").font(.callout).foregroundStyle(Lievre.muted)
            Text(m.counts.sorted { $0.key < $1.key }.map { "\($0.key) \($0.value)" }.joined(separator: " / "))
                .font(.caption).foregroundStyle(Lievre.subtle)
        }
    }

    private func stat(_ label: String, _ n: Int?, bad: Bool = false) -> some View {
        VStack(alignment: .leading, spacing: 1) {
            Text(n.map(String.init) ?? "–").font(.title3.monospacedDigit()).foregroundStyle((n ?? 0) > 0 && bad ? Lievre.danger : Lievre.text)
            Text(label).font(.caption).foregroundStyle(Lievre.subtle)
        }
    }

    static func relative(_ d: Date, now: Date = Date()) -> String {
        let f = RelativeDateTimeFormatter()
        f.locale = Locale(identifier: "ja_JP")
        f.unitsStyle = .full
        return f.localizedString(for: d, relativeTo: now)
    }

    private func copy(_ s: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(s, forType: .string)
    }

    private func revealFailedInbox() {
        guard let root = model.root else { return }
        NSWorkspace.shared.open(root.appendingPathComponent("inbox/failed"))
    }
}

private struct Card<Content: View>: View {
    let title: String
    @ViewBuilder let content: Content

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(title).font(.caption.weight(.semibold)).foregroundStyle(Lievre.accent)
            content
        }
        .padding(16)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Lievre.surface, in: RoundedRectangle(cornerRadius: 8))
        .overlay(RoundedRectangle(cornerRadius: 8).stroke(Lievre.border))
    }
}
