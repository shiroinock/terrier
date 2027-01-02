import Foundation
import Observation
import TerrierKit

/// 「衝突」と「取り込み」の画面の状態。索引の衝突(同じ id・読めないファイル)と、`conflicts/` に置かれた
/// 混ぜられなかった版を並べて見せ、片付ける。片付けは消さずに退避する(コピーを捨てるときだけごみ箱)。
@MainActor
@Observable
final class StatusModel {
    static func xFailureCount(_ manifest: Manifest?) -> Int {
        guard let x = manifest?.x, x.connected else { return 0 }
        return max(0, x.consecutiveFailures ?? 0)
    }

    // 何回続いても、対処する問題は X 同期の 1 件。実際の回数は左下に出す。
    static func ingestIssueCount(_ manifest: Manifest?, inboxFailed: Int) -> Int {
        let captures = manifest?.ingest?.captureFailedTotal ?? 0
        return captures + inboxFailed + (xFailureCount(manifest) > 0 ? 1 : 0)
    }

    // 復帰後も直近の失敗を残す。旧版には回復前のエラーしかない。
    static func syncError(_ x: Manifest.XSync) -> String? {
        guard let code = x.lastFailure ?? x.lastError else { return nil }
        let reason: String = switch code {
        case "seen_dataless": "iCloud から x-seen.tsv を取り寄せられない (EDEADLK)"
        case "seen_write": "x-seen.tsv を保存できない"
        case "seen_read": "x-seen.tsv を読めない"
        case "config_read": "config/x.yaml を読めない"
        case "post_write": "投稿を保存できない"
        case "index_write": "索引を作れない"
        case "state_write": "同期の状態を保存できない"
        case "login_required": "再ログインが必要"
        case "credits": "X の利用残高不足または支出上限"
        case "rate_limited": "X の回数上限"
        default: "同期を完了できない"
        }
        guard let at = x.lastFailureAt ?? x.lastErrorAt else { return reason }
        return "\(reason)（\(at)）"
    }

    enum Entry: Hashable {
        case row(String)     // ConflictRow.id
        case copy(String)    // conflicts/ の相対パス
    }

    struct Side: Identifiable, Equatable {
        var id: String { path }
        var label: String
        var path: String
        var item: EditableItem?
        var error: String?
    }

    struct Message: Equatable {
        var text: String
        var isError: Bool
    }

    private(set) var rows: [ConflictRow] = []
    private(set) var copies: [ConflictCopy] = []
    private(set) var inbox: InboxStatus?
    private(set) var failures: [CaptureFailure] = []
    private(set) var sides: [Side] = []
    private(set) var loadingSides = false
    private(set) var busy = false
    private(set) var requestingPDF = false
    private(set) var pdfError: String?

    func requestPDFs(_ items: [CaptureFailure], root: URL) async {
        guard !requestingPDF else { return }
        let targets = items.filter { failures.contains($0) && $0.canRetryPDF && !$0.pdfRetryPending }
        guard !targets.isEmpty else { return }
        let current = epoch
        requestingPDF = true
        pdfError = nil
        let errors = await Task.detached(priority: .userInitiated) {
            targets.compactMap { item -> String? in
                do {
                    try item.requestPDFRetry(root: root)
                    return nil
                } catch { return error.localizedDescription }
            }
        }.value
        guard epoch == current else { return }
        if let first = errors.first { pdfError = "\(errors.count) 件の取り直しを依頼できませんでした。\(first)" }
        await refresh?()
        if epoch == current { requestingPDF = false }
    }

    var message: Message?
    /// 索引の問い合わせに失敗した理由(前の内容を残したまま出す)
    private(set) var queryError: String?
    private(set) var selection: Entry?

    /// 片付けたが、索引にはまだ残っている衝突(次の索引で消える)
    private var resolved = Set<String>()
    /// `conflicts/` の版の元の資料の置き場所(索引から)
    private var rawMainPaths: [String: String] = [:]
    /// `conflicts/` の版の元の資料の置き場所。索引の場所に、退避の付け替えを当てたもの
    private var mainPaths: [String: String] {
        rawMainPaths.mapValues { redirects[$0] ?? $0 }
    }
    private var loadToken = 0
    /// 読み直しの世代。古い走査があとから着いても、新しい結果を上書きしない
    private var scanToken = 0
    /// 退避し終えたファイル(索引にはまだ載っているもの)。途中で失敗した片付けを、やり直せるように覚える
    private var movedAway = Set<String>()
    /// 退避したファイル → 残したファイル。索引が追いつくまで、一覧の行の場所をここで付け替える
    private(set) var redirects: [String: String] = [:]
    /// 置き場を替えるたびに進む。替える前に始めた片付けの結果を、新しい置き場の状態に入れないため
    private var epoch = 0

    /// 新しい索引を読んだ。索引がもう載せていない場所の付け替えは外す
    /// (世代の新しさでは、片付けのあとに作られた索引かどうか分からない。古い並びの索引なら、付け替えを残す)。
    func pruneRedirects(stillListed: (String) -> Bool) {
        // 重複した id は、索引の資料には先頭の 1 つだけが載る。退避したファイルの覚え(movedAway)は、ここでなく、
        // 衝突の行がまだそのパスを挙げているか(`reload`)で外す
        redirects = redirects.filter { stillListed($0.key) }
    }
    /// 片付けのあとに、索引と置き場を読み直させる(LibraryModel が入れる)
    var refresh: (@MainActor () async -> Void)?

    var visibleRows: [ConflictRow] { rows.filter { !resolved.contains($0.id) } }

    /// 行のファイル(退避し終えたものを除く)
    private func livePaths(_ r: ConflictRow) -> [String] {
        r.paths.split(separator: "\n").map(String.init).filter { !movedAway.contains($0) }
    }
    var conflictCount: Int { visibleRows.count + copies.count }

    func reset() {
        requestingPDF = false; pdfError = nil
        rows = []; copies = []; inbox = nil; failures = []; sides = []; selection = nil
        resolved = []; movedAway = []; redirects = [:]; epoch += 1; queryError = nil; busy = false; rawMainPaths = [:]; message = nil; loadToken += 1; scanToken += 1; loadingSides = false
    }

    /// 索引から読んだもの(同じ id・読めないファイル・本文を取れなかった資料)と、置き場の様子を読み直す。
    /// 読み直しを始める。返す世代を `reload(token:…)` に渡す。あとから始めた読み直しがあれば、この結果は捨てられる。
    func beginScan() -> Int {
        scanToken += 1
        return scanToken
    }

    /// 索引の問い合わせに失敗した。前の内容は残し、理由を出す(空の一覧を「片付けるものはない」と見せない)。
    func scanFailed(token: Int, _ message: String) {
        guard token == scanToken else { return }
        queryError = message
    }

    /// 索引から読んだもの(同じ id・読めないファイル・本文を取れなかった資料)と、置き場の様子で読み直す。
    func reload(root: URL, rows: [ConflictRow], failed: [Item], mainPaths: [String: String]) async {
        let token = beginScan()
        let copies = await Task.detached(priority: .userInitiated) { ConflictStore.copies(root: root) }.value
        await reload(token: token, root: root, rows: rows, failed: failed, copies: copies, mainPaths: mainPaths)
    }

    func reload(token: Int, root: URL, rows: [ConflictRow], failed: [Item], copies: [ConflictCopy], mainPaths: [String: String]) async {
        let (inbox, failures) = await Task.detached(priority: .userInitiated) {
            (InboxStatus.scan(root: root), IngestStatus.failures(root: root, items: failed))
        }.value
        guard !Task.isCancelled, token == scanToken else { return }
        queryError = nil
        self.rows = rows
        self.rawMainPaths = mainPaths
        self.copies = copies
        self.inbox = inbox
        self.failures = failures
        // 片付け済みの印は、索引からもう消えたものを外す
        resolved = resolved.filter { id in rows.contains { $0.id == id } }
        let listed = Set(rows.flatMap { $0.paths.split(separator: "\n").map(String.init) })
        movedAway = movedAway.filter { listed.contains($0) }
        if let s = selection, !has(s) { selection = nil; sides = []; loadingSides = false; loadToken += 1 }
        // 見ている版を、置き場の今の中身に合わせる(iCloud で届いた更新を見せずに、古い版で操作させない)
        else if let s = selection, !busy { await select(s, root: root, keepMessage: true, soft: true) }
    }

    private func has(_ e: Entry) -> Bool {
        switch e {
        case .row(let id): return visibleRows.contains { $0.id == id }
        case .copy(let p): return copies.contains { $0.path == p }
        }
    }

    /// - Parameter soft: 同じ選択の版を読み直すだけ(画面の版は、読み終えるまで残す。ちらつかせない)
    func select(_ e: Entry?, root: URL?, keepMessage: Bool = false, soft: Bool = false) async {
        selection = e
        if !keepMessage { message = nil }
        loadToken += 1
        let token = loadToken
        // 別の選択の版を残さない(新しい選択の見出しとボタンの下に、別の版が出ないように)
        if !soft { sides = []; loadingSides = false }
        guard let e, let root else { return }
        var wanted: [(label: String, path: String)] = []
        switch e {
        case .row(let id):
            guard let r = rows.first(where: { $0.id == id }) else { return }
            if r.kind == "duplicate-id" {
                wanted = livePaths(r).enumerated().map { ("ファイル \($0.offset + 1)", $0.element) }
            }
        case .copy(let p):
            if let c = copies.first(where: { $0.path == p }) {
                if let id = c.itemID, let main = mainPaths[id] { wanted.append(("手元の版", main)) }
                wanted.append(("相手の版", c.path))
            }
        }
        if !soft { loadingSides = true }
        let loaded = await Task.detached(priority: .userInitiated) { () -> [Side] in
            wanted.map { w in
                do { return Side(label: w.label, path: w.path, item: try ItemStore.load(root: root, path: w.path), error: nil) }
                catch { return Side(label: w.label, path: w.path, item: nil, error: "\(error)") }
            }
        }.value
        guard token == loadToken else { return }   // 選び直されていたら捨てる
        sides = loaded
        loadingSides = false
    }

    // MARK: 片付け

    /// 同じ `id` のファイルが複数あるとき、`keep` を残して、ほかは `conflicts/resolved/` に退避する。
    func resolveDuplicate(root: URL, rowID: String, keep: String, mergeMeta: Bool) async {
        guard !busy, let r = rows.first(where: { $0.id == rowID }) else { return }
        // 画面の版が古くなっていないか(見回りで行が読み直されて、ファイルの名前が変わっていないか)
        let live = livePaths(r)
        guard live.contains(keep) else {
            message = Message(text: "画面の内容が古い。開き直してから選ぶ", isError: true)
            return
        }
        let drops = live.filter { $0 != keep }
        let tel = Telemetry.shared
        busy = true
        let ep = epoch
        // 1 つずつ移す。途中で失敗しても、移し終えたものは覚えて、残りをやり直せるようにする
        let result = await Task.detached(priority: .userInitiated) { () -> (moved: [String], error: Error?) in
            var moved: [String] = []
            for d in drops {
                do { try ConflictStore.resolveDuplicate(root: root, keep: keep, drop: d, mergeMeta: mergeMeta); moved.append(d) }
                catch { return (moved, error) }
            }
            return (moved, nil)
        }.value
        guard ep == epoch else { return }   // 待つ間に置き場が替わった(新しい置き場の状態には入れない)
        busy = false
        movedAway.formUnion(result.moved)
        for m in result.moved {
            // 前に付け替えたものが、いま退避したファイルを指していたら、残したファイルへつなぎ直す(A→B のあと B→C なら A→C)
            for (k, v) in redirects where v == m { redirects[k] = keep }
            redirects[m] = keep
        }
        if let e = result.error {
            message = Message(text: "片付けられなかった(\(result.moved.count)/\(drops.count) 件は移した): \(e)", isError: true)
            tel.log(.warn, "duplicate resolve failed", ["item.id": .string(r.itemID ?? ""), "dropped": .int(result.moved.count), "merge.meta": .bool(mergeMeta)], error: e)
        } else {
            resolved.insert(rowID)
            message = Message(text: "残す版を決めた。ほかの版は conflicts/resolved/ に置いた(\(drops.count) 件)", isError: false)
            tel.log(.info, "duplicate resolved", ["item.id": .string(r.itemID ?? ""), "dropped": .int(drops.count), "merge.meta": .bool(mergeMeta)])
        }
        await refreshCopies(root: root)
    }

    /// `conflicts/` の相手の版を、手元の版に代えて使う。
    func adoptCopy(root: URL, copy: String) async {
        guard !busy, let c = copies.first(where: { $0.path == copy }) else { return }
        guard let id = c.itemID, let main = mainPaths[id] else {
            message = Message(text: "元の資料が索引に見つからない。相手の版に置き換えられない", isError: true)
            return
        }
        let applied = await run("copy.adopt", ["item.id": .string(id)]) {
            try ConflictStore.adoptCopy(root: root, main: main, copy: copy)
            return "相手の版に置き換えた。手元の版は conflicts/resolved/ に置いた"
        }
        if applied { await refreshCopies(root: root) }
    }

    /// 相手の版を使わない(手元の版を残して、コピーをごみ箱へ)。
    func discardCopy(root: URL, copy: String) async {
        guard !busy, let c = copies.first(where: { $0.path == copy }) else { return }
        let applied = await run("copy.discard", ["item.id": .string(c.itemID ?? "")]) {
            try ConflictStore.discardCopy(root: root, copy: copy)
            return "相手の版をごみ箱へ移した"
        }
        if applied { await refreshCopies(root: root) }
    }

    /// - Returns: 結果を反映したか(待つ間に置き場が替わっていたら false)
    @discardableResult
    private func run(_ name: String, _ attrs: TelemetryAttributes, _ work: @escaping @Sendable () throws -> String) async -> Bool {
        busy = true
        let ep = epoch
        let result = await Task.detached(priority: .userInitiated) { () -> Result<String, Error> in Result { try work() } }.value
        guard ep == epoch else { return false }
        busy = false
        switch result {
        case .success(let text):
            message = Message(text: text, isError: false)
        case .failure(let e):
            message = Message(text: "片付けられなかった: \(e)", isError: true)
            Telemetry.shared.log(.warn, "conflict action failed", attrs.merging(["action": .string(name)]) { a, _ in a }, error: e)
        }
        return true
    }

    /// 片付けのあと。走査中の古い結果を捨てさせ、置き場と索引を読み直し、選んでいる版を並べ直す(メッセージは残す)。
    private func refreshCopies(root: URL) async {
        let token = beginScan()
        let ep = epoch
        let c = await Task.detached { ConflictStore.copies(root: root) }.value
        guard ep == epoch else { return }   // 待つ間に置き場が替わった
        if token == scanToken { copies = c }
        if let s = selection, !has(s) { selection = nil; sides = []; loadingSides = false; loadToken += 1 }
        await refresh?()
        if let s = selection { await select(s, root: root, keepMessage: true) }
    }
}
