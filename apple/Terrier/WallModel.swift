import AppKit
import Observation
import SwiftUI
import TerrierKit

/// 壁の 1 枚。X の投稿と、スクラップブックに入れたほかの資料(記事・動画・メモ)。
struct WallCell: Identifiable, Hashable {
    let item: Item
    let text: String
    /// カードに出す文。行の数が限られるので、空の行に場所を使わない
    let brief: String
    let images: [URL]
    let quoteAuthor: String?
    let quoteText: String?
    let briefQuote: String?
    let author: String
    let handle: String?

    var id: String { item.id }
    /// 元のページ
    var page: URL? { item.url.flatMap(URL.init(string:)).flatMap { ["http", "https"].contains($0.scheme?.lowercased()) ? $0 : nil } }
    var pageLabel: String { handle == nil ? "元のページを開く" : "X で開く" }
    /// 索引の文は 600 字、引用は 300 字(どちらも Unicode の符号の数)で切り、終わりの空白を落として「…」を付けてある。
    /// 全部は、開いたときにファイルから読む
    let isCut: Bool
    /// 高さに関わる中身の印(索引が作り直されて中身が増えても、`updated` は変わらないことがある)
    let shape: Int

    init(item: Item, card: PostCard?) {
        self.item = item
        images = (card?.images ?? []).filter(PictureStore.isAllowed)
        quoteAuthor = card?.quoteAuthor
        quoteText = card?.quoteText
        let who = Self.author(title: item.title, url: item.url)
        if let card {
            text = card.text
            author = who.name
            handle = who.handle
        } else {
            text = item.title.isEmpty ? item.excerpt : item.title
            author = item.channelName ?? item.site ?? "メモ"
            handle = nil
        }
        brief = Self.brief(text, keepParagraphs: images.isEmpty)
        briefQuote = quoteText.map { Self.brief($0, keepParagraphs: false) }
        func cut(_ s: String?, _ n: Int) -> Bool { s.map { $0.hasSuffix("…") && $0.unicodeScalars.count > n * 9 / 10 } ?? false }
        isCut = card != nil && (cut(text, 600) || cut(quoteText, 300))
        var h = Hasher()
        h.combine(text); h.combine(quoteText); h.combine(quoteAuthor); h.combine(images.isEmpty)
        shape = h.finalize()
    }

    /// 前後の空きと、見えない字だけの行を落とす。文だけのカードでは、段落の間の空きを 1 行だけ残す
    static func brief(_ s: String, keepParagraphs: Bool) -> String {
        // 字の無い行:空白のほか、幅の無い字・点字の空白・ハングルの埋め草など
        let blank = CharacterSet.whitespacesAndNewlines.union(.controlCharacters).union(CharacterSet(charactersIn: "\u{200B}\u{200C}\u{200D}\u{2060}\u{FEFF}\u{FE0E}\u{FE0F}\u{2800}\u{3164}\u{FFA0}\u{115F}\u{1160}"))
        var out: [String] = [], gap = false
        for line in s.components(separatedBy: .newlines) {
            if line.unicodeScalars.allSatisfy(blank.contains) { gap = !out.isEmpty; continue }
            if gap, keepParagraphs { out.append("") }
            gap = false
            out.append(line.trimmingCharacters(in: .whitespaces))
        }
        return out.joined(separator: "\n")
    }

    /// 丸の中の字:名前の、はじめの文字か数字(記号や飾りで始まる名前もあるので)
    var initial: String {
        let c = author.first { $0.isLetter || $0.isNumber } ?? author.first { !$0.isWhitespace } ?? "?"
        return String(c).uppercased()
    }

    /// 自動の題は「名前 (@user): 冒頭」。人が題を変えていたら、URL の @user を使う
    static func author(title: String, url: String?) -> (name: String, handle: String?) {
        var user: String?
        if let u = url.flatMap(URL.init(string:)), u.pathComponents.count > 2, u.pathComponents[1] != "i" { user = u.pathComponents[1] }
        if let r = title.range(of: #" \(@[A-Za-z0-9_]{1,15}\)(:|$)"#, options: .regularExpression) {
            let handle = title[r].drop { $0 != "@" }.dropFirst().prefix { $0 != ")" }
            return (String(title[..<r.lowerBound]), String(handle))
        }
        return (user.map { "@" + $0 } ?? "X の投稿", user)
    }
}

/// 投稿を石積みに並べる画面の状態。並びは ID だけで全部持ち、中身は見えるところまで少しずつ読む。
@MainActor
@Observable
final class WallModel {
    static let page = 60
    nonisolated static let gap: CGFloat = 16
    static let widths: ClosedRange<Double> = 200...440

    private(set) var ids: [String] = []
    private(set) var cells: [String: WallCell] = [:]
    /// 列ごとの資料の ID(上から)。いちど置いた資料は、画像の大きさがあとで分かっても、別の列へ移さない
    private(set) var columns: [[String]] = []
    private(set) var aspects: [URL: Double] = [:]
    /// 絞り込みが変わるたびに増える(画面を先頭に戻すため)
    private(set) var generation = 0
    private(set) var problem: String?
    private(set) var books: [CollectionRow] = []
    private(set) var bookCounts: [String: Int] = [:]
    private(set) var needsNewIndex = false
    /// 開いている資料。並びから外れても(貼って「まだ貼っていない」から消えても)、閉じるまでは出しておく
    private(set) var opened: WallCell?
    private(set) var creating = false
    /// garenne に渡すために選んだ資料(選んだ順)
    private(set) var picked: [String] = []
    private(set) var isHanding = false
    /// 試験では、本物の garenne を開かないように替える
    @ObservationIgnored var openGarenne: @MainActor (URL) async -> String? = HandOver.open
    var onlyUnpasted = false { didSet { if oldValue != onlyUnpasted { opened = nil; picked = []; reload(keepPlace: false) } } }
    /// つまみで決める、カードの幅の目安。実際の幅は、列が端から端までちょうど埋まるように決める
    var targetWidth: Double {
        didSet {
            guard oldValue != targetWidth else { return }
            defaults.set(targetWidth, forKey: "wall.cardWidth")
            if width > 0 { settle(after: .milliseconds(60)) }
        }
    }
    /// いまのカードの幅。窓の幅が変わっているあいだは、列の数と高さをそのままに、これだけが変わる
    private(set) var cardWidth: CGFloat = 280
    /// 中身の高さ
    private(set) var contentHeight: CGFloat = 0
    /// 描くカード(見えている所と、その少し先)
    private(set) var shown: [String] = []

    let pictures: PictureStore
    let handed: HandedStore
    @ObservationIgnored private var expired = Date.distantPast
    private let defaults: UserDefaults
    private var index: LibraryIndex?
    private var root: URL?
    private var filter: ItemFilter = .xPosts
    private var search = ""
    private var loaded = 0
    private var loading = false
    private var wantsMore = false
    private var token = 0
    struct Spot: Equatable { var column: Int, y: CGFloat, picture: CGFloat, height: CGFloat }
    private var width: CGFloat = 0
    /// 高さを測ってある幅。`cardWidth` と違うのは、幅が変わっている途中だけ
    private(set) var layoutWidth: CGFloat = 280
    private var columnCount = 1
    private var ends: [CGFloat] = []
    private(set) var spot: [String: Spot] = [:]
    @ObservationIgnored let scroller = WallScroller()
    @ObservationIgnored private var settling: Task<Void, Never>?
    @ObservationIgnored private var shownFor: [ClosedRange<CGFloat>] = []
    private var members: [String: Set<String>] = [:]
    /// 索引にまだ出ていない、入れる・外すの変更
    private struct Pending {
        var changes: [String: Bool] = [:]   // スクラップブックの ID → 入れる(true)・外す(false)
        var orders: [String: Int] = [:]     // その変更が、何番目の頼みか
        var running = 0
        var saved: Date?
    }
    private var pending: [String: Pending] = [:]
    private var order = 0
    private var changedSinceOpen = false
    private var pendingBooks: [CollectionRow] = []
    private var saving: [String: Task<Void, Never>] = [:]
    private struct HeightKey: Hashable { let id: String, shape: Int, width: Int, chips: Bool }
    private var textHeights: [HeightKey: CGFloat] = [:]
    private let ruler = NSHostingController(rootView: AnyView(EmptyView()))
    /// 衝突の片付けで退避した場所を、残したファイルの場所に直す
    @ObservationIgnored var resolvePath: (String) -> String = { $0 }

    init(pictures: PictureStore, handed: HandedStore, defaults: UserDefaults) {
        self.pictures = pictures
        self.handed = handed
        self.defaults = defaults
        let w = defaults.double(forKey: "wall.cardWidth")
        targetWidth = Self.widths.contains(w) ? w : 280
        scroller.moved = { [weak self] in self?.scrolled() }
    }

    var isEmpty: Bool { ids.isEmpty }
    var isSettled: Bool { !loading }

    // MARK: 索引

    /// 索引を読み直した(置き場を選び直したときは nil で呼んでから)。
    func update(index: LibraryIndex?, root: URL?) {
        if root != self.root {
            members = [:]; pending = [:]; pendingBooks = []; textHeights = [:]; aspects = [:]; opened = nil; picked = []; problem = nil
        }
        self.index = index
        self.root = root
        needsNewIndex = index.map { !$0.hasCards() } ?? false
        refreshBooks()
        catchUp()
        sweepHanded()
        guard let index, !needsNewIndex, let images = try? index.cardImages() else { return }
        // 索引から消えた投稿の写しは、ここで消す(CLI が別の Mac で消したときも、同期された索引で分かる)
        Task { await pictures.keep(only: images) }
    }

    private func refreshBooks() {
        guard let index else { books = pendingBooks; bookCounts = [:]; return }
        let rows = ((try? index.collections()) ?? []).filter { $0.kind == "scrapbook" }
        let known = Set(rows.map(\.id))
        pendingBooks.removeAll { known.contains($0.id) }
        books = rows + pendingBooks
        bookCounts = (try? index.collectionCounts()) ?? [:]
    }

    /// 索引が追いついた変更を外し、開いている資料を新しい中身にする
    private func catchUp() {
        guard let index else { return }
        let ids = Array(Set(pending.keys).union(opened.map { [$0.id] } ?? []))
        guard !ids.isEmpty, let items = try? index.items(ids: ids), let now = try? index.collectionIDs(itemIDs: ids) else { return }
        for it in items { accept(it, Set(now[it.id] ?? [])); reheight(it.id) }
        if let o = opened {
            let card = needsNewIndex ? nil : (try? index.cards(ids: [o.id]))?[o.id]
            opened = items.first { $0.id == o.id }.map { WallCell(item: $0, card: card) }
        }
    }

    private func accept(_ item: Item, _ books: Set<String>) {
        members[item.id] = books
        if let p = pending[item.id], p.running == 0, let saved = p.saved, let u = Self.date(item.updated), u >= saved { pending[item.id] = nil }
    }

    func isBook(_ id: String) -> Bool { books.contains { $0.id == id } }

    func show(filter: ItemFilter, search: String) {
        let same = filter == self.filter && search == self.search && generation > 0
        self.filter = filter
        self.search = search
        if !same { opened = nil; picked = [] }
        reload(keepPlace: same)
    }

    func open(_ id: String) {
        opened = cells[id]
        changedSinceOpen = false
    }

    func close() {
        opened = nil
        // 開いているあいだに入れ先を変えたら、並びに合わせる(開いている途中で、下の壁を動かさない)
        if changedSinceOpen, onlyUnpasted || filter != .xPosts { reload(keepPlace: true) }
        changedSinceOpen = false
    }

    // MARK: garenne に渡す

    func togglePick(_ id: String) {
        if let i = picked.firstIndex(of: id) { picked.remove(at: i); return }
        // 索引を読み直しているあいだは、もう無い資料のカードがまだ見えていることがある
        if picked.count < HandOver.limit, ids.contains(id) { picked.append(id) }
    }

    /// 選んでいるあいだ、中身の下に空けておく高さ
    var bottomRoom: CGFloat { picked.isEmpty ? 0 : PickBar.room }

    func clearPicks() { picked = [] }

    /// 渡せたら、渡したものの選択を外す。渡せなければ、選んだまま、わけを出す
    @discardableResult
    func handOver(_ ids: [String]) -> Task<Void, Never>? {
        guard !isHanding else { return nil }   // 続けて押しても、2 度は渡さない
        guard let url = HandOver.url(ids) else { problem = "この資料は、garenne に渡せない(ID の形が違う)。"; return nil }
        problem = nil
        isHanding = true
        return Task {
            defer { isHanding = false }
            let new: [String]
            do { new = try await copyForHandOver(ids) } catch {
                let why = (error as? HandedStore.Failure)?.description ?? error.localizedDescription
                problem = "garenne に渡さなかった。渡す資料を手元に写せない: \(why)"
                return
            }
            if let why = await openGarenne(url) {
                problem = why
                let handed = handed
                await Task.detached { handed.drop(new) }.value
            } else {
                picked.removeAll(where: ids.contains)
            }
        }
    }

    /// 渡す資料の文と、縮めた画像を、garenne の下の CLI から読める所に写す。
    /// - Returns: 新しく写した資料の ID
    private func copyForHandOver(_ ids: [String]) async throws -> [String] {
        guard let index, let root else { throw HandedStore.Failure.notAnItem }
        let items = try index.items(ids: ids)
        guard Set(items.map(\.id)) == Set(ids) else { throw HandedStore.Failure.notAnItem }
        let cards = needsNewIndex ? [:] : try index.cards(ids: ids)
        let got = await handOverPictures(ids.flatMap { id in (cards[id]?.images ?? []).map { (id, $0) } })
        let sources = items.map { HandedStore.Source(id: $0.id, path: resolvePath($0.path), pictures: got[$0.id] ?? []) }
        let handed = handed
        return try await Task.detached(priority: .userInitiated) { try handed.put(root: root, sources) }.value
    }

    /// 投稿の画像の写し。まだ見ていないものは、カードに出すときと同じに取る。取れないもの(X から消えた・つながらない)は
    /// 長くは待たずに除く(`terrier show` が、手元に無いと出す)
    private func handOverPictures(_ list: [(id: String, url: URL)]) async -> [String: [URL]] {
        let pictures = pictures
        let work = Task {
            await withTaskGroup(of: (String, URL)?.self) { group in
                for p in list { group.addTask { (try? await pictures.picture(itemID: p.id, url: p.url)).map { (p.id, $0.file) } } }
                var out: [String: [URL]] = [:]
                for await r in group { if let r { out[r.0, default: []].append(r.1) } }
                return out
            }
        }
        let clock = Task { try await Task.sleep(for: .seconds(10)); work.cancel() }
        defer { clock.cancel() }
        return await work.value
    }

    /// 索引を読み直したとき、消えた資料と、中身の消えた投稿の写しを消す(別の Mac で消したときも、ここで分かる)
    private func sweepHanded() {
        guard let index, let root else { return }
        let handed = handed
        Task.detached(priority: .utility) {
            let ids = handed.ids()
            guard !ids.isEmpty, let items = try? index.items(ids: ids) else { return }
            handed.sweep(root: root, paths: Dictionary(items.map { ($0.id, $0.path) }, uniquingKeysWith: { a, _ in a }))
        }
    }

    /// 7 日たった写しを消す(見回りのたびに呼ばれるので、1 時間に 1 回だけ)
    func expireHanded(now: Date = Date()) {
        guard now.timeIntervalSince(expired) >= 3600 else { return }
        expired = now
        let handed = handed
        Task.detached(priority: .utility) { handed.expire(now: now) }
    }

    /// - Parameter keepPlace: 見ている場所を動かさず、読んであるところまで読み直す
    private func reload(keepPlace: Bool) {
        token += 1
        loading = false
        wantsMore = false
        let want = keepPlace ? max(loaded, Self.page) : Self.page
        if !keepPlace { generation += 1; cells = [:]; clearPlaces(); scroller.scroll(to: 0) }
        loaded = 0
        guard let index else { ids = []; picked = []; cells = [:]; replacing = false; clearPlaces(); return }
        do {
            var list = try index.itemIDs(filter: filter, search: search)
            if case .collection(let book) = filter {
                // 索引が追いつく前の変更も、並びに出す
                list.removeAll { pending[$0]?.changes[book] == false }
                let known = Set(list)
                if search.isEmpty { list = pending.filter { $0.value.changes[book] == true && !known.contains($0.key) }.keys.sorted(by: >) + list }
            } else if onlyUnpasted {
                var pasted = Set<String>()
                for b in books { pasted.formUnion(try index.itemIDs(filter: .collection(b.id))) }
                for id in pending.keys { if collections(of: id).contains(where: isBook) { pasted.insert(id) } else { pasted.remove(id) } }
                list.removeAll { pasted.contains($0) }
            }
            ids = list
        } catch {
            ids = []
            problem = "索引を読めなかった: \(error)"
        }
        // 並びから消えたものを、見えないまま渡さない(索引を読めなかったときは、全部外れる)
        if !picked.isEmpty { let known = Set(ids); picked.removeAll { !known.contains($0) } }
        load(want, replace: true)
    }

    /// 終わりに近いカードが見えたら、続きを読む
    private func readAhead() {
        guard loaded > 0, loaded < ids.count, !shown.isEmpty else { return }
        guard !Set(ids[max(0, loaded - 24)..<loaded]).isDisjoint(with: shown) else { return }
        if loading { wantsMore = true } else { load(Self.page, replace: false) }
    }

    func load(_ n: Int, replace: Bool = false) {
        guard let index else { return }
        let part = Array(ids[loaded..<min(ids.count, loaded + n)])
        guard !part.isEmpty else { replacing = false; cells = [:]; clearPlaces(); return }
        if replace { replacing = true }
        let token = self.token, withCards = !needsNewIndex, pictures = self.pictures, known = aspects
        loading = true
        Task {
            // 索引の読み出しは、画面を止めないように裏で行う
            let r = await Task.detached(priority: .userInitiated) { () -> Result<([(Item, Set<String>)], [WallCell]), Error> in
                Result {
                    let items = try index.items(ids: part)
                    let cards = withCards ? try index.cards(ids: part) : [:]
                    let inBooks = try index.collectionIDs(itemIDs: part)
                    return (items.map { ($0, Set(inBooks[$0.id] ?? [])) }, items.map { WallCell(item: $0, card: cards[$0.id]) })
                }
            }.value
            guard token == self.token else { return }
            guard case .success(let (items, fresh)) = r else {
                loading = false
                if replace { replacing = false; loaded = min(ids.count, columns.reduce(0) { $0 + $1.count }) }   // 前の並びのまま続ける
                if case .failure(let e) = r { problem = "索引を読めなかった: \(e)" }
                return
            }
            // 手元に写しのある画像は、置く前に大きさが分かる
            var learned: [URL: Double] = [:]
            for c in fresh { if let u = c.images.first, known[u] == nil, let p = await pictures.cached(itemID: c.id, url: u) { learned[u] = p.aspect } }
            guard token == self.token else { return }
            aspects.merge(learned) { _, b in b }
            for (it, b) in items { accept(it, b) }
            loaded += part.count
            if replace { cells = Dictionary(uniqueKeysWithValues: fresh.map { ($0.id, $0) }) } else { for c in fresh { cells[c.id] = c } }
            if replace, !columns.isEmpty { keepPlaces(fresh.map(\.id)) } else { append(fresh.map(\.id)) }
            loading = false
            replacing = false
            if wantsMore { wantsMore = false; if loaded < ids.count { load(Self.page) } } else { readAhead() }
        }
    }

    private static func date(_ s: String) -> Date? { ISO8601DateFormatter().date(from: s) }

    // MARK: 並べる

    /// 画像を開く大きさ。幅が少し変わるたびに開き直さないように、段にする
    private(set) var pixels = 640

    /// 列の数。目安の幅にいちばん近くなる数にする。`current` があれば、境目では今の数を保つ(少しの動きで行ったり来たりしない)
    static func columns(in width: CGFloat, target: CGFloat, current: Int? = nil) -> Int {
        let ideal = (width - gap) / (target + gap)
        if let current, abs(ideal - CGFloat(current)) < 0.6 { return max(1, current) }
        return max(1, Int(ideal.rounded()))
    }

    /// 列が端から端まで埋まる幅
    nonisolated static func fill(_ width: CGFloat, columns n: Int) -> CGFloat { max(1, (width - gap * CGFloat(n + 1)) / CGFloat(n)) }

    /// 画面の幅が変わった。動いているあいだは、置いた列と高さのまま幅だけを合わせ、止まってから 1 回だけ並べ直す
    func resize(width w: CGFloat) {
        guard w > 0, abs(w - width) >= 0.5 else { return }
        let first = width == 0
        width = w
        if first {
            columnCount = Self.columns(in: w, target: targetWidth)
            cardWidth = Self.fill(w, columns: columnCount)
            layoutWidth = cardWidth
            place()
        } else {
            cardWidth = Self.fill(w, columns: columnCount)
            settle(after: .milliseconds(140))
        }
    }

    /// 幅が変わっている途中か、並べ直すのを待っている
    @ObservationIgnored private(set) var isMoving = false
    /// 動いているあいだに高さの変わったカード。止まってから直す
    @ObservationIgnored private var late: Set<String> = []
    /// 索引を読み直していて、`loaded` がまだ戻っていない
    @ObservationIgnored private var replacing = false

    private func settle(after wait: Duration) {
        settling?.cancel()
        isMoving = true
        settling = Task { [weak self] in
            try? await Task.sleep(for: wait)
            // 窓の端をつかんだまま止まっているあいだと、索引を読み直しているあいだは待つ
            while !Task.isCancelled, let self, self.scroller.isDragging || self.replacing { try? await Task.sleep(for: .milliseconds(50)) }
            guard !Task.isCancelled else { return }
            await self?.rearrange()
            guard !Task.isCancelled, let self else { return }
            self.isMoving = false
            let late = self.late
            self.late = []
            for id in late { self.reheight(id) }
        }
    }

    /// 新しい幅での高さを、画面を止めないように少しずつ測り、そろったら 1 回で並べ直す
    private func rearrange() async {
        let n = Self.columns(in: width, target: targetWidth, current: columnCount), w = Self.fill(width, columns: n)
        guard n != columnCount || w != layoutWidth else { return }
        if textHeights.count > 60_000 { textHeights = textHeights.filter { $0.key.width == Self.key(layoutWidth) } }
        var from = 0
        while from < loaded {
            let start = Date()
            while from < min(loaded, ids.count), Date().timeIntervalSince(start) < 0.006 {
                if let c = cells[ids[from]] { _ = textHeight(c, width: w) }
                from += 1
            }
            try? await Task.sleep(for: .milliseconds(4))
            guard !Task.isCancelled else { return }
        }
        // 測っているあいだに、索引の読み直しが始まった。済むまで待って、測り直す
        guard !replacing else {
            while replacing { try? await Task.sleep(for: .milliseconds(50)); if Task.isCancelled { return } }
            return await rearrange()
        }
        keepingView(animated: true) {
            columnCount = n
            layoutWidth = w
            cardWidth = w
            place()
        }
    }

    /// 並べ直しても、いちばん上に見えているカードを同じ高さに保つ
    private func keepingView(animated: Bool, _ change: () -> Void) {
        guard let seen = scroller.visible, seen.minY > Self.gap, let (id, y) = topCard(seen) else {
            withAnimation(animated ? Self.motion : nil) { change(); showCards() }
            return
        }
        let before = spot, wasShown = shown
        change()
        guard let now = spot[id]?.y else { showCards(); return }
        let target = min(max(0, seen.minY + now - y), max(0, contentHeight + bottomRoom - seen.height)), move = target - seen.minY
        guard animated, Self.motion != nil else { scroller.scroll(to: target); showCards(at: target); return }
        // まず、見た目を変えずに全体をずらしてスクロールの場所を合わせ、そこから新しい場所へ動かす
        let after = spot
        var none = Transaction()
        none.disablesAnimations = true
        withTransaction(none) {
            for i in wasShown { if var s = before[i] { s.y += move; spot[i] = s } }
            scroller.scroll(to: target)
        }
        withAnimation(Self.motion) { spot = after; showCards(at: target) }
    }

    static var motion: Animation? { NSWorkspace.shared.accessibilityDisplayShouldReduceMotion ? nil : .easeOut(duration: 0.22) }

    private func topCard(_ seen: CGRect) -> (String, CGFloat)? {
        shown.compactMap { i in spot[i].map { (i, $0.y, $0.y + $0.height) } }.filter { $0.2 > seen.minY && $0.1 < seen.maxY }
            .min { ($0.1 < seen.minY ? seen.minY - $0.1 : $0.1 - seen.minY, $0.0) < ($1.1 < seen.minY ? seen.minY - $1.1 : $1.1 - seen.minY, $1.0) }.map { ($0.0, $0.1) }
    }

    /// カードを置く場所
    func frame(_ id: String) -> CGRect {
        guard let s = spot[id] else { return .zero }
        return CGRect(x: Self.gap + CGFloat(s.column) * (cardWidth + Self.gap), y: s.y, width: cardWidth, height: s.height)
    }

    func pictureHeight(_ id: String) -> CGFloat { spot[id]?.picture ?? 0 }

    private func scrolled() {
        // 描いてある所の端に近づいたときだけ、描くカードを選び直す
        guard scroller.allVisible.contains(where: { v in !shownFor.contains { v.minY - 200 >= $0.lowerBound && v.maxY + 200 <= $0.upperBound } }) else { return }
        showCards()
    }

    private func showCards(at top: CGFloat? = nil) {
        var seen = scroller.allVisible.map { ($0.minY, $0.height) }
        if let top, let v = scroller.visible { seen = seen.filter { $0.0 != v.minY } + [(top, v.height)] }
        if seen.isEmpty { seen = [(0, 1200)] }
        shownFor = seen.map { y, h in
            let reach = max(400, h * 0.5)
            return (y <= reach ? -.greatestFiniteMagnitude : y - reach)...(y + h + reach)
        }
        var out: [String] = [], had = Set<String>()
        for col in columns {
            for part in shownFor {
                // 列の中は上から順なので、はじめの 1 枚を二分して探す
                var lo = 0, hi = col.count
                while lo < hi { let m = (lo + hi) / 2; if let s = spot[col[m]], s.y + s.height < part.lowerBound { lo = m + 1 } else { hi = m } }
                while lo < col.count, let s = spot[col[lo]], s.y <= part.upperBound { if had.insert(col[lo]).inserted { out.append(col[lo]) }; lo += 1 }
            }
        }
        if out != shown { shown = out }
        readAhead()
    }

    private func clearPlaces() { columns = []; ends = []; spot = [:]; shown = []; contentHeight = 0 }

    private func place() {
        let p = min(1200, Int((layoutWidth * 2 / 320).rounded(.up)) * 320)
        if p != pixels { pixels = p }
        columns = Array(repeating: [], count: columnCount)
        ends = Array(repeating: Self.gap, count: columnCount)
        spot = [:]
        append(ids.prefix(loaded).filter { cells[$0] != nil })
    }

    private func append(_ new: [String]) {
        var cols = columns
        if cols.count != columnCount { cols = Array(repeating: [], count: columnCount); ends = Array(repeating: Self.gap, count: columnCount) }
        for id in new where spot[id] == nil {
            let c = ends.indices.min { ends[$0] < ends[$1] }!
            cols[c].append(id)
            put(id, in: c)
        }
        columns = cols
        contentHeight = ends.max() ?? 0
        showCards()
    }

    private func put(_ id: String, in c: Int) {
        let (p, h) = heights(id)
        spot[id] = Spot(column: c, y: ends[c], picture: p, height: h)
        ends[c] += h + Self.gap
    }

    /// 読み直したあと、残っているカードは置いた列のままにし、新しいものだけを足す(新しい投稿は上へ)
    private func keepPlaces(_ now: [String]) {
        keepingView(animated: false) {
            let left = Set(now), old = spot
            var cols = columns.map { $0.filter { left.contains($0) } }
            let first = now.firstIndex { old[$0] != nil } ?? 0
            var added = Array(repeating: [String](), count: cols.count)
            for (i, id) in now[..<first].enumerated() { added[i % cols.count].append(id) }
            for c in cols.indices { cols[c] = added[c] + cols[c] }
            columns = cols
            spot = [:]
            ends = Array(repeating: Self.gap, count: cols.count)
            for c in cols.indices { for id in cols[c] { put(id, in: c) } }
            append(now)
        }
    }

    /// 1 枚の高さが変わった(画像の大きさが分かった・貼ったスクラップブックの名前が付いた):同じ列の、下のカードをずらす
    private func reheight(_ id: String) {
        guard let s = spot[id] else { return }
        guard !isMoving else { late.insert(id); return }
        let (p, h) = heights(id)
        guard h != s.height || p != s.picture else { return }
        spot[id]?.picture = p
        spot[id]?.height = h
        ends[s.column] += h - s.height
        if let i = columns[s.column].firstIndex(of: id) { for below in columns[s.column][(i + 1)...] { spot[below]?.y += h - s.height } }
        contentHeight = ends.max() ?? 0
        showCards()
    }

    /// 画像の部分と、カード全体の高さ
    private func heights(_ id: String) -> (picture: CGFloat, all: CGFloat) {
        guard let cell = cells[id] else { return (0, 0) }
        var p: CGFloat = 0
        if let first = cell.images.first {
            let aspect = cell.images.count > 1 ? 1.4 : min(3, max(0.5, aspects[first] ?? 1.33))
            p = (layoutWidth / aspect).rounded()
        }
        return (p, p + textHeight(cell, width: layoutWidth))
    }

    private static func key(_ w: CGFloat) -> Int { Int((w * 10).rounded()) }

    /// 文の部分は、出すものと同じ部品で高さを測る(1 枚・1 つの幅につき 1 回)
    private func textHeight(_ cell: WallCell, width w: CGFloat) -> CGFloat {
        let chips = !bookNames(of: cell.id).isEmpty
        let key = HeightKey(id: cell.id, shape: cell.shape, width: Self.key(w), chips: chips)
        if let h = textHeights[key] { return h }
        ruler.rootView = AnyView(CardText(cell: cell, books: chips ? ["本"] : []).frame(width: w))
        let h = ruler.sizeThatFits(in: CGSize(width: w, height: .greatestFiniteMagnitude)).height.rounded(.up)
        textHeights[key] = h
        return h
    }

    func learned(_ url: URL, aspect: Double, itemID id: String) {
        guard aspects[url] != aspect else { return }
        aspects[url] = aspect
        reheight(id)
    }

    // MARK: スクラップブック

    func collections(of id: String) -> Set<String> {
        var now = members[id] ?? []
        for (book, on) in pending[id]?.changes ?? [:] { if on { now.insert(book) } else { now.remove(book) } }
        return now
    }

    func bookNames(of id: String) -> [String] {
        let on = collections(of: id)
        return on.isEmpty ? [] : books.filter { on.contains($0.id) }.map(\.title)
    }

    func count(of book: String) -> Int {
        var n = bookCounts[book] ?? 0
        for (id, p) in pending {
            guard let on = p.changes[book], on != (members[id]?.contains(book) == true) else { continue }
            n += on ? 1 : -1
        }
        return n
    }

    /// 入れる・外す。画面はすぐ変え、ファイルに書けなかったら戻す。同じ資料への変更は、頼んだ順に 1 つずつ書く。
    @discardableResult
    func set(_ id: String, in book: String, to on: Bool) -> Task<Void, Never>? {
        guard let root, let cell = cells[id] ?? (opened?.id == id ? opened : nil) else { return nil }
        order += 1
        let mine = order
        var p = pending[id] ?? Pending()
        p.changes[book] = on
        p.orders[book] = mine
        p.running += 1
        pending[id] = p
        reheight(id)
        changedSinceOpen = true
        problem = nil
        let path = resolvePath(cell.item.path), previous = saving[id]
        let t = Task {
            await previous?.value
            let result = await Task.detached(priority: .userInitiated) { () -> Result<Date?, Error> in
                Result {
                    let base = try ItemStore.load(root: root, path: path)
                    var edited = base
                    edited.collections.removeAll { $0 == book }
                    if on { edited.collections.append(book) }
                    _ = try ItemStore.save(root: root, path: path, base: base, mine: edited)
                    return try ItemStore.load(root: root, path: path).updated.flatMap { ISO8601DateFormatter().date(from: $0) }
                }
            }.value
            guard root == self.root, var p = pending[id] else { return }
            p.running -= 1
            switch result {
            case .success(let saved):
                p.saved = saved ?? Date()
            case .failure(let e):
                // 書けなかった変更だけを戻す(同じスクラップブックに、あとから頼まれた変更があれば、そちらに任せる)
                if p.orders[book] == mine { p.changes[book] = nil; p.orders[book] = nil }
                problem = "「\(cell.author)」の資料を保存できなかった: \(e)"
            }
            pending[id] = p.running == 0 && p.changes.isEmpty ? nil : p
            reheight(id)
        }
        saving[id] = t
        return t
    }

    /// 新しいスクラップブックを作る。`adding` があれば、その資料を入れる。
    func createBook(_ title: String, adding id: String? = nil) async -> CollectionRow? {
        guard let root, !creating else { return nil }   // 作っている途中に、もう一度頼まれた
        creating = true
        defer { creating = false }
        let r = await Task.detached(priority: .userInitiated) { Result { try ScrapbookStore.create(root: root, title: title) } }.value
        guard root == self.root else { return nil }
        switch r {
        case .success(let row):
            problem = nil
            pendingBooks.append(row)
            books.append(row)
            if let id { set(id, in: row.id, to: true) }
            return row
        case .failure(let e):
            problem = "\(e)"
            return nil
        }
    }
}

/// 画面に出す大きさまで縮めて開いた画像。使っていないものは、メモリーが要るときに捨てられる
enum PictureMemory {
    private final class Box { let image: CGImage; init(_ i: CGImage) { image = i } }
    nonisolated(unsafe) private static let cache: NSCache<NSString, Box> = {
        let c = NSCache<NSString, Box>()
        c.totalCostLimit = 256 << 20
        return c
    }()

    static func image(_ file: URL, pixels: Int) async -> CGImage? {
        let key = "\(file.path)|\(pixels)" as NSString
        if let b = cache.object(forKey: key) { return b.image }
        return await Task.detached(priority: .userInitiated) { () -> CGImage? in
            guard let src = CGImageSourceCreateWithURL(file as CFURL, [kCGImageSourceShouldCache: false] as CFDictionary) else { return nil }
            let opt: [CFString: Any] = [kCGImageSourceCreateThumbnailFromImageAlways: true, kCGImageSourceShouldCacheImmediately: true,
                                        kCGImageSourceThumbnailMaxPixelSize: pixels]
            guard let i = CGImageSourceCreateThumbnailAtIndex(src, 0, opt as CFDictionary) else { return nil }
            cache.setObject(Box(i), forKey: key, cost: i.bytesPerRow * i.height)
            return i
        }.value
    }
}
