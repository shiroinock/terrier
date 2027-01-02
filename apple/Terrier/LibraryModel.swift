import Foundation
import Observation
import SwiftUI
import TerrierKit

/// 画面の状態。索引は読むだけ。置き場の外(Caches)に写したものを開く。
@MainActor
@Observable
final class LibraryModel {
    static let pageSize = 500

    var root: URL?
    var filter: ItemFilter = .inbox { didSet { if oldValue != filter { reloadItems() } } }
    var search = "" { didSet { if oldValue != search { reloadItems() } } }
    /// 選んでいる資料の ID。変えるのは `select(_:)` だけ
    /// (`didSet` の中で書き戻すと、Observation の setter を通ってまた `didSet` が呼ばれ、終わらなくなる)
    private(set) var selection: String?
    let editor = ItemEditor()
    let status = StatusModel()
    /// X のブックマークとスクラップブックを、カードで並べる画面
    let wall: WallModel
    let vault: VaultModel
    enum Screen: Equatable { case items, conflicts, ingest, vault }
    /// 3 ペインの代わりに出す画面(衝突・取り込みの状況)。変えるのは `show(_:)` だけ
    private(set) var screen: Screen = .items
    /// 直している途中の資料(絞り込みを変えて一覧から消えても、画面に残す)
    private var held: Item?
    /// 保存した資料の、索引にまだ出ていない変更(索引の `updated` が追いつくまで一覧に重ねて見せる)
    private var pending: [String: (item: Item, baseUpdated: String)] = [:]

    private(set) var counts = Counts()
    private(set) var tree: [CollectionNode] = []
    private(set) var tags: [(tag: String, count: Int)] = []
    private(set) var items: [Item] = []
    private(set) var hasMore = false
    private(set) var manifest: Manifest?
    /// 索引が開けない問題(同期の途中など)と、一覧の問い合わせの問題は別に持つ。表示は合わせたもの
    private var loadProblem: String?
    private var queryProblem: String?
    var problem: String? { queryProblem ?? loadProblem }

    private var index: LibraryIndex?
    private var loadedSum: String?
    /// 直近に開けなかった索引(manifest の sha256 と大きさ)。変わるまで読み直さない
    private var failedKey: String?
    private var failedAt = Date.distantPast
    private static let retryAfter: TimeInterval = 60
    private var watcher: Task<Void, Never>?
    private let cacheDir: URL
    private let defaults: UserDefaults

    /// - Parameter configFile: CLI と同じ設定ファイル。試験では nil か一時のパスを渡す(実の設定を読まない)。
    init(cacheDir: URL? = nil, defaults: UserDefaults = Entry.userDefaults, env: [String: String] = Entry.userEnvironment,
         configFile: URL? = Entry.userConfigFile,
         pictures: PictureStore? = nil, vault: VaultModel? = nil, stateDir: URL = Entry.userStateDir) {
        self.vault = vault ?? VaultModel()
        self.defaults = defaults
        self.cacheDir = cacheDir ?? FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask)[0]
            .appendingPathComponent("dev.shiroinock.terrier")
        wall = WallModel(pictures: pictures ?? PictureStore(dir: self.cacheDir.appendingPathComponent("images")),
                         handed: HandedStore(stateDir: stateDir), defaults: defaults)
        root = RootResolver.resolve(env: env, configFile: configFile, saved: defaults.string(forKey: "root"))
        wall.resolvePath = { [weak self] in self?.status.redirects[$0] ?? $0 }
        status.refresh = { [weak self] in await self?.refreshStatus() }
    }


    /// List の選択の束縛。選び直しは `select(_:)` を通す
    var selectionBinding: Binding<String?> {
        Binding(get: { self.selection }, set: { self.select($0) })
    }

    /// 資料を選ぶ(nil は選択を外す)。同じ資料なら何もしない。
    /// 直している途中の資料からは離れない(未保存の変更を失わないため)。
    func select(_ id: String?) {
        guard id != selection else { return }
        let tel = Telemetry.shared
        // 選択の受付からひとつのスパンにする(拒否・選択解除の分岐でも閉じる)
        let span = tel.startSpan("item.select", ["item.id": .string(id ?? "")])
        if editor.isDirty {
            editor.notice = .failed("未保存の変更がある。保存か取り消しをしてから、別の資料を選ぶ")
            tel.log(.info, "selection refused: unsaved changes", ["item.id": .string(id ?? "")], span: span)
            span.end()
            return
        }
        selection = id
        held = selectedItem
        let item = held
        tel.log(.debug, "selection changed", ["item.id": .string(id ?? ""), "item.type": .string(item?.type ?? "")], span: span)
        guard let item else {
            span.end()
            Task { await editor.select(root: root, item: nil) }
            return
        }
        span.setAttribute("item.type", .string(item.type))
        Task {
            await Telemetry.$currentSpan.withValue(span) {
                await editor.select(root: root, item: item)
            }
            if editor.itemID != item.id {
                tel.log(.debug, "item load superseded", ["item.id": .string(item.id)], span: span)
            } else if let e = editor.loadError {
                tel.log(.warn, "item load failed", ["item.id": .string(item.id)], content: ["error": e], span: span)
            } else if editor.base == nil {
                tel.log(.debug, "item load superseded", ["item.id": .string(item.id)], span: span)
            } else {
                tel.log(.debug, "item loaded", ["item.id": .string(item.id)], span: span)
            }
            span.end()
        }
    }

    /// カードの壁で見せる絞り込みか(ほかは、一覧と閲覧の 2 ペイン)
    func isWall(_ f: ItemFilter) -> Bool {
        switch f {
        case .xPosts: return true
        case .collection(let id): return wall.isBook(id)
        default: return false
        }
    }

    /// サイドバーで選んだ。直している途中の資料があるうちは、壁へ移らない(閲覧の画面ごと消えるため)。
    func go(to f: ItemFilter) {
        if isWall(f), editor.isDirty {
            editor.notice = .failed("未保存の変更がある。保存か取り消しをしてから、別の画面へ移る")
            return
        }
        filter = f
        show(.items)
    }

    /// 画面を切り替える。直している途中の資料があるうちは離れない(未保存の変更を失わないため)。
    func show(_ s: Screen) {
        guard s != screen else { return }
        if s != .items, editor.isDirty {
            editor.notice = .failed("未保存の変更がある。保存か取り消しをしてから、別の画面へ移る")
            return
        }
        screen = s
        if s == .conflicts || s == .ingest { scheduleStatusRefresh() }
        if s == .items { refreshSelectionAfterStatusScreen() }
    }

    /// 衝突の片付けで、選んでいた資料のファイルが退避されたり、中身が替わったりしている。
    /// 付け替えを当てた行で、中身を読み直す(古い場所・古い本文を見せない)。
    private func refreshSelectionAfterStatusScreen() {
        // 一覧の行を、退避の付け替えを当てて並べ直してから、選んでいる資料を読み直す
        reloadItems()
        guard let it = selectedItem else { return }
        let root = self.root
        Task { await editor.select(root: root, item: it) }
    }

    /// 画面切り替えと索引更新が重なっても、最後に頼んだ走査の完了を待てるようにする。
    private(set) var statusRefresh: Task<Void, Never>?
    private func scheduleStatusRefresh() {
        statusRefresh?.cancel()
        statusRefresh = Task {
            guard !Task.isCancelled else { return }
            await refreshStatus()
        }
    }

    /// 衝突と取り込みの画面の中身を、索引と置き場から読み直す。
    func refreshStatus() async {
        guard let root, let index else { return }
        // 世代は最初に取る(あとから始めた読み直しが先に終わっても、古い結果が上書きしないように)
        let token = status.beginScan()
        let rows: [ConflictRow], failed: [Item]
        do {
            rows = try index.conflicts()
            failed = try index.captureFailed()
        } catch {
            status.scanFailed(token: token, "索引を読めなかった: \(error)")
            return
        }
        // `conflicts/` の版の元の資料(索引から引く)
        let copies = await Task.detached(priority: .userInitiated) { ConflictStore.copies(root: root) }.value
        guard root == self.root else { return }
        var mains: [String: String] = [:]
        for c in copies {
            guard let id = c.itemID, mains[id] == nil else { continue }
            do {
                if let it = try index.item(id: id) { mains[id] = it.path }
            } catch {
                // 引けなかったことを「元の資料が無い」と取らない(手元の版が見つからないと思って、相手の版を捨てさせないため)
                status.scanFailed(token: token, "索引を読めなかった: \(error)")
                return
            }
        }
        await status.reload(token: token, root: root, rows: rows, failed: failed, copies: copies, mainPaths: mains)
    }

    var selectedItem: Item? { items.first { $0.id == selection } ?? (editor.isDirty && held?.id == selection ? held : nil) }

    /// コレクションの選択肢(ツリーを平らにして、同じ ID は 1 つに)
    var flatCollections: [CollectionRow] {
        var seen = Set<String>()
        var out: [CollectionRow] = []
        func walk(_ nodes: [CollectionNode]) {
            for n in nodes {
                if seen.insert(n.collection.id).inserted { out.append(n.collection) }
                walk(n.children ?? [])
            }
        }
        walk(tree)
        return out + wall.books
    }

    /// 編集・保存の操作。保存できたら、索引が追いつくまでの間、一覧に変更を重ねる。
    func mutate(_ op: () async -> SaveOutcome?) async {
        guard let id = selection else { return }
        let outcome = await Telemetry.shared.withSpan("item.save", ["item.id": .string(id)]) { _ in await op() }
        // 混ぜられなかった版が増えた。待たずに始める(待つ間に別の資料が選ばれると、下で読む editor.base が替わってしまう)
        if case .savedWithConflict? = outcome { scheduleStatusRefresh() }
        guard let outcome, outcome != .unchanged, let b = editor.base else { return }
        guard let i = items.firstIndex(where: { $0.id == id }) else { return }
        var it = items[i]
        // 重ねる前の索引の updated。前の保存の重ねが残っていれば、その元のまま
        let baseUpdated = pending[id]?.baseUpdated ?? it.updated
        it.title = b.title; it.status = b.status; it.tags = b.tags
        if let u = b.updated { it.updated = u }
        if it.isVideo { it.watchState = b.watchState }
        items[i] = it
        pending[id] = (it, baseUpdated)
    }

    private func overlay(_ list: [Item]) -> [Item] {
        // 衝突の片付けで退避したファイルを指す行は、残したファイルに付け替える(索引が追いつくまで)
        var list = list
        if !status.redirects.isEmpty {
            for i in list.indices { if let to = status.redirects[list[i].path] { list[i].path = to } }
        }
        guard !pending.isEmpty else { return list }
        return list.map { idx in
            guard let p = pending[idx.id] else { return idx }
            // 索引の updated が保存前のままで、中身がまだ違う間だけ重ねる(索引が追いついたか、別の変更が入ったら外す)
            if idx.updated == p.baseUpdated, p.item.updated != idx.updated || !Self.same(idx, p.item) { return p.item }
            pending[idx.id] = nil
            return idx
        }
    }

    private static func same(_ a: Item, _ b: Item) -> Bool {
        a.title == b.title && a.status == b.status && a.tags == b.tags && a.watchState == b.watchState
    }

    func start() {
        Telemetry.shared.log(.info, "model started", ["root.set": .bool(root != nil)])
        watcher?.cancel()
        watcher = Task { [weak self] in
            // 索引は CLI が差し替える。manifest が変わったら読み直す
            while !Task.isCancelled {
                // self は 1 周ごとに握り直す(眠っている間は握らない)
                guard await self?.tick() != nil else { return }
                try? await Task.sleep(for: .seconds(5))
            }
        }
    }

    private func tick() async -> Bool {
        await reloadIndex()
        wall.sweepHanded()
        // 受付箱の件数や `conflicts/` は索引と別に変わるので、画面を開いている間は見回りのたびに読み直す
        if screen == .conflicts || screen == .ingest { await refreshStatus() }
        return true
    }

    func choose(root url: URL) async {
        await Telemetry.shared.withSpan("root.open") { span in
            Telemetry.shared.log(.info, "root chosen", content: ["root": url.path], span: span)
            await chooseRoot(url)
            Telemetry.shared.log(.info, "root opened", ["items": .int(items.count), "index.loaded": .bool(manifest != nil)], span: span)
        }
    }

    private func chooseRoot(_ url: URL) async {
        defaults.set(url.path, forKey: "root")
        root = url
        // 前の置き場の中身を残さない(新しい置き場の索引が開けないときに、前の一覧が見えないように)
        editor.cancelEdit(); held = nil; pending = [:]
        index = nil; loadedSum = nil; failedKey = nil; manifest = nil; loadProblem = nil; queryProblem = nil
        counts = Counts(); tree = []; tags = []; items = []; hasMore = false; selection = nil
        screen = .items; status.reset()
        wall.update(index: nil, root: root)
        vault.look(root: root)
        await reloadIndex()
    }

    /// manifest を読み、中身(library.sqlite の sha256)が変わっていたら開き直す。
    /// 重い読み込みと sha256 の計算は、メインの外で行う。
    func reloadIndex() async {
        guard let root else { return }
        let span = Telemetry.shared.startSpan("index.load")
        let cacheDir = self.cacheDir
        let known = loadedSum
        let failed = (Date().timeIntervalSince(failedAt) < Self.retryAfter) ? failedKey : nil
        let outcome = await Task.detached(priority: .userInitiated) { () -> Outcome in
            let url = root.appendingPathComponent("index/manifest.json")
            guard let m = try? Manifest.read(from: url) else { return .noManifest }
            guard let info = m.files["library.sqlite"] else { return .failed(m, "manifest に library.sqlite が無い", "") }
            if info.sha256 == known { return .unchanged(m) }
            // 同じ失敗の繰り返しを避ける鍵。大きさだけだと、同じ大きさの新しい中身が届いても気付けないので、更新日時も入れる
            let attrs = try? FileManager.default.attributesOfItem(atPath: root.appendingPathComponent("index/library.sqlite").path)
            let size = attrs?[.size] as? Int
            let mtime = (attrs?[.modificationDate] as? Date)?.timeIntervalSince1970
            let key = "\(info.sha256):\(size ?? -1):\(mtime ?? 0)"
            if key == failed { return .unchanged(m, stillFailing: true) }
            do {
                let l = try IndexLoader.loadWithSum(root: root, cacheDir: cacheDir, manifest: m)
                return .loaded(m, l)
            } catch {
                return .failed(m, "\(error)", key)
            }
        }.value
        // 置き場が選び直されていたら、古い読み込みの結果は捨てる
        guard root == self.root else { span.discard(); return }
        let tel = Telemetry.shared
        switch outcome {
        case .noManifest:
            if index == nil { manifest = nil }
            if index == nil {
                let msg = "索引がまだ無い(index/manifest.json が読めない)。Mac で terrier index build を流す"
                if loadProblem != msg { tel.log(.warn, "index missing", span: span); span.end() } else { span.discard() }
                loadProblem = msg
            } else {
                span.discard()
            }
        case .unchanged(let m, let stillFailing):
            span.discard()   // 5 秒ごとの見回りで変わりが無いときは、記録しない
            // 一度も開けていないときは manifest を入れない(入れると、開けない索引の画面から空の 3 ペインに切り替わる)
            if index != nil { manifest = m }
            if !stillFailing { loadProblem = nil }
        case .loaded(let m, let l):
            tel.log(.info, "index loaded", ["generation": .int(m.generation)], span: span)
            span.end()
            manifest = m
            index = l.index
            status.pruneRedirects { l.index.hasItem(path: $0) }
            loadedSum = l.sha256
            failedKey = nil
            loadProblem = nil
            refreshSide()
            wall.update(index: l.index, root: root)
            reloadItems()
            scheduleStatusRefresh()
        case .failed(let m, let message, let key):
            tel.log(.warn, "index load failed", ["generation": .int(m.generation), "previous.kept": .bool(index != nil)],
                    content: ["error": message], span: span)
            span.end()
            // 同期の途中などで開けないときは、前の索引を使い続ける
            if index != nil { manifest = m }
            failedKey = key
            failedAt = Date()
            loadProblem = message
        }
    }

    private enum Outcome: Sendable {
        case noManifest
        case unchanged(Manifest, stillFailing: Bool = false)
        case loaded(Manifest, LoadedIndex)
        case failed(Manifest, String, String)
    }

    private func refreshSide() {
        guard let index else { return }
        counts = (try? index.counts()) ?? Counts()
        tree = (try? index.collectionTree()) ?? []
        tags = (try? index.tags()) ?? []
    }

    func reloadItems() {
        guard let index else { items = []; hasMore = false; return }
        if isWall(filter) {
            items = []; hasMore = false; queryProblem = nil
            if selection != nil { select(nil) }
            wall.show(filter: filter, search: search)
            return
        }
        do {
            items = overlay(try index.items(filter: filter, search: search, limit: Self.pageSize))
            hasMore = items.count == Self.pageSize
            if let s = selection, !items.contains(where: { $0.id == s }), !editor.isDirty { select(nil) }
            queryProblem = nil
        } catch {
            queryProblem = "\(error)"
        }
    }

    func loadMore() {
        guard let index, hasMore else { return }
        if let more = try? index.items(filter: filter, search: search, limit: Self.pageSize, offset: items.count) {
            items += overlay(more)
            hasMore = more.count == Self.pageSize
        }
    }

    func title(for filter: ItemFilter) -> String {
        switch filter {
        case .inbox: return "受信箱"
        case .all: return "すべて"
        case .unwatched: return "未視聴"
        case .watched: return "視聴済み"
        case .archived: return "アーカイブ"
        case .xPosts: return "X のブックマーク"
        case .tag(let t): return "#\(t)"
        case .collection(let id): return collectionTitle(id) ?? "コレクション"
        }
    }

    private func collectionTitle(_ id: String) -> String? {
        if let b = wall.books.first(where: { $0.id == id }) { return b.title }
        func find(_ nodes: [CollectionNode]) -> String? {
            for n in nodes {
                if n.collection.id == id { return n.collection.title }
                if let t = find(n.children ?? []) { return t }
            }
            return nil
        }
        return find(tree)
    }
}
