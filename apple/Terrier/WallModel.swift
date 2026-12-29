import AppKit
import Observation
import SwiftUI
import TerrierKit

/// 壁の 1 枚。X の投稿と、スクラップブックに入れたほかの資料(記事・動画・メモ)。
struct WallCell: Identifiable, Hashable {
    let item: Item
    let text: String
    let images: [URL]
    let quoteAuthor: String?
    let quoteText: String?
    let author: String
    let handle: String?

    var id: String { item.id }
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
        func cut(_ s: String?, _ n: Int) -> Bool { s.map { $0.hasSuffix("…") && $0.unicodeScalars.count > n * 9 / 10 } ?? false }
        isCut = card != nil && (cut(text, 600) || cut(quoteText, 300))
        var h = Hasher()
        h.combine(text); h.combine(quoteText); h.combine(quoteAuthor); h.combine(images.isEmpty)
        shape = h.finalize()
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
    static let gap: CGFloat = 16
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
    var onlyUnpasted = false { didSet { if oldValue != onlyUnpasted { opened = nil; reload(keepPlace: false) } } }
    /// カードの幅。窓の幅を変えても、変わるのは列の数だけ(高さを測り直さないため)
    var cardWidth: Double {
        didSet {
            guard oldValue != cardWidth else { return }
            defaults.set(cardWidth, forKey: "wall.cardWidth")
            place()
        }
    }

    let pictures: PictureStore
    private let defaults: UserDefaults
    private var index: LibraryIndex?
    private var root: URL?
    private var filter: ItemFilter = .xPosts
    private var search = ""
    private var loaded = 0
    private var loading = false
    private var wantsMore = false
    private var token = 0
    private var columnCount = 1
    private var ends: [CGFloat] = []
    private var spot: [String: (column: Int, height: CGFloat)] = [:]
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

    init(pictures: PictureStore, defaults: UserDefaults) {
        self.pictures = pictures
        self.defaults = defaults
        let w = defaults.double(forKey: "wall.cardWidth")
        cardWidth = Self.widths.contains(w) ? w : 280
    }

    var isEmpty: Bool { ids.isEmpty }
    var isSettled: Bool { !loading }

    // MARK: 索引

    /// 索引を読み直した(置き場を選び直したときは nil で呼んでから)。
    func update(index: LibraryIndex?, root: URL?) {
        if root != self.root {
            members = [:]; pending = [:]; pendingBooks = []; textHeights = [:]; aspects = [:]; opened = nil; problem = nil
        }
        self.index = index
        self.root = root
        needsNewIndex = index.map { !$0.hasCards() } ?? false
        refreshBooks()
        catchUp()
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
        for it in items { accept(it, Set(now[it.id] ?? [])) }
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
        if !same { opened = nil }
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

    /// - Parameter keepPlace: 見ている場所を動かさず、読んであるところまで読み直す
    private func reload(keepPlace: Bool) {
        token += 1
        loading = false
        wantsMore = false
        let want = keepPlace ? max(loaded, Self.page) : Self.page
        if !keepPlace { generation += 1; cells = [:]; clearPlaces() }
        loaded = 0
        guard let index else { ids = []; cells = [:]; clearPlaces(); return }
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
        load(want, replace: true)
    }

    /// 終わりに近いカードが見えた
    func appeared(_ id: String) {
        guard loaded > 0, loaded < ids.count, ids[max(0, loaded - 24)..<loaded].contains(id) else { return }
        if loading { wantsMore = true } else { load(Self.page, replace: false) }
    }

    func load(_ n: Int, replace: Bool = false) {
        guard let index else { return }
        let part = Array(ids[loaded..<min(ids.count, loaded + n)])
        guard !part.isEmpty else { cells = [:]; clearPlaces(); return }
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
            if wantsMore { wantsMore = false; if loaded < ids.count { load(Self.page) } }
        }
    }

    private static func date(_ s: String) -> Date? { ISO8601DateFormatter().date(from: s) }

    // MARK: 並べる

    func resize(width: CGFloat) {
        let n = max(1, Int((width - Self.gap) / (cardWidth + Self.gap)))
        guard n != columnCount else { return }
        columnCount = n
        place()
    }

    private func clearPlaces() { columns = []; ends = []; spot = [:] }

    private func place() {
        clearPlaces()
        append(ids.prefix(loaded).filter { cells[$0] != nil })
    }

    private func append(_ new: [String]) {
        var cols = columns
        if cols.count != columnCount { cols = Array(repeating: [], count: columnCount); ends = Array(repeating: 0, count: columnCount) }
        for id in new where spot[id] == nil {
            let c = ends.indices.min { ends[$0] < ends[$1] }!
            cols[c].append(id)
            put(id, in: c)
        }
        columns = cols
    }

    private func put(_ id: String, in c: Int) {
        let h = height(id) + Self.gap
        spot[id] = (c, h)
        ends[c] += h
    }

    /// 読み直したあと、残っているカードは置いた列のままにし、新しいものだけを足す(新しい投稿は上へ)
    private func keepPlaces(_ now: [String]) {
        let left = Set(now)
        for (id, s) in spot where !left.contains(id) { ends[s.column] -= s.height; spot[id] = nil }
        var cols = columns.map { $0.filter { left.contains($0) } }
        let first = now.firstIndex { spot[$0] != nil } ?? 0
        var added = Array(repeating: [String](), count: cols.count)
        for (i, id) in now[..<first].enumerated() {
            added[i % cols.count].append(id)
            put(id, in: i % cols.count)
        }
        for c in cols.indices where !added[c].isEmpty { cols[c] = added[c] + cols[c] }
        columns = cols
        append(now)
    }

    func pictureHeight(_ cell: WallCell) -> CGFloat {
        guard let first = cell.images.first else { return 0 }
        let aspect = cell.images.count > 1 ? 1.4 : min(3, max(0.5, aspects[first] ?? 1.33))
        return (cardWidth / aspect).rounded()
    }

    func height(_ id: String) -> CGFloat {
        guard let cell = cells[id] else { return 0 }
        return pictureHeight(cell) + textHeight(cell)
    }

    /// 文の部分は、出すものと同じ部品で高さを測る(1 枚 1 回)
    private func textHeight(_ cell: WallCell) -> CGFloat {
        let chips = !bookNames(of: cell.id).isEmpty
        let key = HeightKey(id: cell.id, shape: cell.shape, width: Int(cardWidth), chips: chips)
        if let h = textHeights[key] { return h }
        ruler.rootView = AnyView(CardText(cell: cell, books: chips ? ["本"] : []).frame(width: cardWidth))
        let h = ruler.sizeThatFits(in: CGSize(width: cardWidth, height: .greatestFiniteMagnitude)).height.rounded(.up)
        textHeights[key] = h
        return h
    }

    func learned(_ url: URL, aspect: Double, itemID id: String) {
        guard aspects[url] != aspect else { return }
        aspects[url] = aspect
        guard let s = spot[id] else { return }
        let h = height(id) + Self.gap
        ends[s.column] += h - s.height
        spot[id] = (s.column, h)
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
