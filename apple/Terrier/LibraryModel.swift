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
    var selection: String?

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
    init(cacheDir: URL? = nil, defaults: UserDefaults = .standard, env: [String: String] = ProcessInfo.processInfo.environment,
         configFile: URL? = RootResolver.defaultConfigFile(env: ProcessInfo.processInfo.environment,
                                                           home: FileManager.default.homeDirectoryForCurrentUser)) {
        self.defaults = defaults
        self.cacheDir = cacheDir ?? FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask)[0]
            .appendingPathComponent("dev.shiroinock.terrier")
        root = RootResolver.resolve(env: env, configFile: configFile, saved: defaults.string(forKey: "root"))
    }


    var selectedItem: Item? { items.first { $0.id == selection } }

    func start() {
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
        return true
    }

    func choose(root url: URL) async {
        defaults.set(url.path, forKey: "root")
        root = url
        // 前の置き場の中身を残さない(新しい置き場の索引が開けないときに、前の一覧が見えないように)
        index = nil; loadedSum = nil; failedKey = nil; manifest = nil; loadProblem = nil; queryProblem = nil
        counts = Counts(); tree = []; tags = []; items = []; hasMore = false; selection = nil
        await reloadIndex()
    }

    /// manifest を読み、中身(library.sqlite の sha256)が変わっていたら開き直す。
    /// 重い読み込みと sha256 の計算は、メインの外で行う。
    func reloadIndex() async {
        guard let root else { return }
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
        guard root == self.root else { return }
        switch outcome {
        case .noManifest:
            if index == nil { manifest = nil }
            if index == nil { loadProblem = "索引がまだ無い(index/manifest.json が読めない)。Mac で terrier index build を流す" }
        case .unchanged(let m, let stillFailing):
            // 一度も開けていないときは manifest を入れない(入れると、開けない索引の画面から空の 3 ペインに切り替わる)
            if index != nil { manifest = m }
            if !stillFailing { loadProblem = nil }
        case .loaded(let m, let l):
            manifest = m
            index = l.index
            loadedSum = l.sha256
            failedKey = nil
            loadProblem = nil
            refreshSide()
            reloadItems()
        case .failed(let m, let message, let key):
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
        do {
            items = try index.items(filter: filter, search: search, limit: Self.pageSize)
            hasMore = items.count == Self.pageSize
            if let s = selection, !items.contains(where: { $0.id == s }) { selection = nil }
            queryProblem = nil
        } catch {
            queryProblem = "\(error)"
        }
    }

    func loadMore() {
        guard let index, hasMore else { return }
        if let more = try? index.items(filter: filter, search: search, limit: Self.pageSize, offset: items.count) {
            items += more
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
        case .tag(let t): return "#\(t)"
        case .collection(let id): return collectionTitle(id) ?? "コレクション"
        }
    }

    private func collectionTitle(_ id: String) -> String? {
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
