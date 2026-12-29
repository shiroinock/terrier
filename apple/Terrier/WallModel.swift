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
    /// 索引の文は途中で切ってある。全部は、開いたときにファイルから読む
    var isCut: Bool { text.count > 600 && text.hasSuffix("…") }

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
    /// 開いている資料
    var open: String?
    var onlyUnpasted = false { didSet { if oldValue != onlyUnpasted { reload(keepPlace: false) } } }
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
    private var token = 0
    private var columnCount = 1
    private var members: [String: Set<String>] = [:]
    /// 保存したが、索引にまだ出ていない入れ先
    private var pending: [String: (books: Set<String>, saved: Date)] = [:]
    private var pendingBooks: [CollectionRow] = []
    private var saving: [String: Task<Void, Never>] = [:]
    private var textHeights: [String: CGFloat] = [:]
    private let ruler = NSHostingController(rootView: AnyView(EmptyView()))

    init(pictures: PictureStore, defaults: UserDefaults) {
        self.pictures = pictures
        self.defaults = defaults
        let w = defaults.double(forKey: "wall.cardWidth")
        cardWidth = Self.widths.contains(w) ? w : 280
    }

    var isEmpty: Bool { ids.isEmpty }

    // MARK: 索引

    /// 索引を読み直した(置き場を選び直したときは nil で呼んでから)。
    func update(index: LibraryIndex?, root: URL?) {
        if root != self.root {
            members = [:]; pending = [:]; pendingBooks = []; textHeights = [:]; aspects = [:]; open = nil; problem = nil
        }
        self.index = index
        self.root = root
        needsNewIndex = index.map { !$0.hasCards() } ?? false
        refreshBooks()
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

    func isBook(_ id: String) -> Bool { books.contains { $0.id == id } }

    func show(filter: ItemFilter, search: String) {
        let same = filter == self.filter && search == self.search && generation > 0
        self.filter = filter
        self.search = search
        if !same { open = nil }
        reload(keepPlace: same)
    }

    /// - Parameter keepPlace: 索引が新しくなっただけ。見ている場所を動かさず、読んであるところまで読み直す
    private func reload(keepPlace: Bool) {
        token += 1
        loading = false
        let want = keepPlace ? max(loaded, Self.page) : Self.page
        if !keepPlace { generation += 1 }
        guard let index else { ids = []; cells = [:]; columns = []; loaded = 0; return }
        do {
            ids = try index.itemIDs(filter: filter, search: search)
            if onlyUnpasted, filter == .xPosts {
                var pasted = Set<String>()
                for b in books { pasted.formUnion(try index.itemIDs(filter: .collection(b.id))) }
                for (id, p) in pending { if p.books.contains(where: isBook) { pasted.insert(id) } else { pasted.remove(id) } }
                ids.removeAll { pasted.contains($0) }
            }
            problem = nil
        } catch {
            ids = []
            problem = "索引を読めなかった: \(error)"
        }
        loaded = 0
        if !keepPlace { cells = [:]; columns = [] }
        load(want, replace: true)
    }

    /// 終わりに近いカードが見えた
    func appeared(_ id: String) {
        guard !loading, loaded < ids.count, loaded >= 1 else { return }
        if ids[max(0, loaded - 24)..<loaded].contains(id) { load(Self.page, replace: false) }
    }

    private func load(_ n: Int, replace: Bool) {
        guard let index else { return }
        let part = Array(ids[loaded..<min(ids.count, loaded + n)])
        guard !part.isEmpty else { cells = [:]; columns = []; return }
        let token = self.token
        loading = true
        do {
            let items = try index.items(ids: part)
            let cards = needsNewIndex ? [:] : try index.cards(ids: part)
            let inBooks = try index.collectionIDs(itemIDs: part)
            let fresh = items.map { WallCell(item: $0, card: cards[$0.id]) }
            for it in items {
                members[it.id] = Set(inBooks[it.id] ?? [])
                // 索引が保存に追いついた
                if let p = pending[it.id], let u = Self.date(it.updated), u >= p.saved { pending[it.id] = nil }
            }
            loaded += part.count
            Task {
                // 手元に写しのある画像は、置く前に大きさが分かる
                for c in fresh { for u in c.images.prefix(1) where aspects[u] == nil {
                    if let p = await pictures.cached(itemID: c.id, url: u) { aspects[u] = p.aspect }
                } }
                guard token == self.token else { return }
                if replace { cells = [:] }
                for c in fresh { cells[c.id] = c }
                if replace { place() } else { append(fresh.map(\.id)) }
                loading = false
            }
        } catch {
            loading = false
            problem = "索引を読めなかった: \(error)"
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

    private func place() {
        columns = Array(repeating: [], count: columnCount)
        append(ids.prefix(loaded).filter { cells[$0] != nil })
    }

    private func append(_ new: [String]) {
        var cols = columns.count == columnCount ? columns : Array(repeating: [], count: columnCount)
        var ends = cols.map { $0.reduce(CGFloat(0)) { $0 + height($1) + Self.gap } }
        for id in new {
            let c = ends.indices.min { ends[$0] < ends[$1] }!
            cols[c].append(id)
            ends[c] += height(id) + Self.gap
        }
        columns = cols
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
        let key = "\(cell.id)|\(cell.item.updated)|\(Int(cardWidth))|\(chips)"
        if let h = textHeights[key] { return h }
        ruler.rootView = AnyView(CardText(cell: cell, books: chips ? ["本"] : []).frame(width: cardWidth))
        let h = ruler.sizeThatFits(in: CGSize(width: cardWidth, height: .greatestFiniteMagnitude)).height.rounded(.up)
        textHeights[key] = h
        return h
    }

    func learned(_ url: URL, aspect: Double) {
        if aspects[url] != aspect { aspects[url] = aspect }
    }

    // MARK: スクラップブック

    func collections(of id: String) -> Set<String> { pending[id]?.books ?? members[id] ?? [] }

    func bookNames(of id: String) -> [String] {
        let on = collections(of: id)
        return books.filter { on.contains($0.id) }.map(\.title)
    }

    func count(of book: String) -> Int {
        var n = bookCounts[book] ?? 0
        for (id, p) in pending {
            let was = members[id]?.contains(book) == true
            if p.books.contains(book) != was { n += was ? -1 : 1 }
        }
        return n
    }

    /// 入れる・外す。画面はすぐ変え、ファイルに書けなかったら戻す。同じ資料への変更は、頼んだ順に 1 つずつ書く。
    @discardableResult
    func set(_ id: String, in book: String, to on: Bool) -> Task<Void, Never>? {
        guard let root, let cell = cells[id] else { return nil }
        let before = pending[id]
        var now = collections(of: id)
        if on { now.insert(book) } else { now.remove(book) }
        pending[id] = (now, .distantFuture)
        problem = nil
        let path = cell.item.path, previous = saving[id]
        let t = Task {
            await previous?.value
            let result = await Task.detached(priority: .userInitiated) { () -> Result<Date?, Error> in
                Result {
                    let base = try ItemStore.load(root: root, path: path)
                    var mine = base
                    mine.collections.removeAll { $0 == book }
                    if on { mine.collections.append(book) }
                    _ = try ItemStore.save(root: root, path: path, base: base, mine: mine)
                    return try ItemStore.load(root: root, path: path).updated.flatMap { ISO8601DateFormatter().date(from: $0) }
                }
            }.value
            guard root == self.root else { return }
            switch result {
            case .success(let saved):
                if let p = pending[id] { pending[id] = (p.books, saved ?? Date()) }
            case .failure(let e):
                // 書けなかった 1 つだけを戻す(あとから頼まれた分は残す)
                if var p = pending[id] {
                    if on { p.books.remove(book) } else { p.books.insert(book) }
                    pending[id] = p.books == (before?.books ?? members[id] ?? []) ? before : p
                }
                problem = "「\(cell.author)」の資料を保存できなかった: \(e)"
            }
        }
        saving[id] = t
        return t
    }

    /// 新しいスクラップブックを作る。`adding` があれば、その資料を入れる。
    func createBook(_ title: String, adding id: String? = nil) async -> CollectionRow? {
        guard let root else { return nil }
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
