import Foundation

/// 一覧用の索引(library.sqlite)の読み出し。
/// SQLite の接続は読み出しだけで、OS の SQLite は直列(serialized)で動くので、スレッドをまたいで渡してよい。
public final class LibraryIndex: @unchecked Sendable {
    public let manifest: Manifest
    private let db: SQLiteDB

    public init(path: String, manifest: Manifest) throws {
        self.db = try SQLiteDB(path: path)
        self.manifest = manifest
    }

    // MARK: 一覧と検索

    static let itemColumns = """
        i.id, i.path, i.type, i.title, i.url, i.site, i.status, i.created, i.updated, i.published, i.thumbnail,
        i.excerpt, i.capture_state, i.watch_state, i.video_id, i.channel_name, i.duration, i.shorts
        """

    /// 絞り込みと検索を SQL の FROM と WHERE にする。
    private static func condition(_ filter: ItemFilter, _ search: String) -> (sql: String, binds: [SQLiteDB.Bind]) {
        var wheres: [String] = []
        var binds: [SQLiteDB.Bind] = []
        switch filter {
        case .inbox: wheres.append("i.status = 'inbox'")
        case .all: break
        case .unwatched: wheres.append("i.type = 'video' AND i.watch_state = 'unwatched' AND i.status = 'inbox'")
        case .watched: wheres.append("i.type = 'video' AND i.watch_state = 'watched'")
        case .archived: wheres.append("i.status = 'archived'")
        case .xPosts:
            // 投稿の形は CLI(internal/urlnorm)と同じ。問い合わせ(?url=…)の中の URL は見ない。
            // プロフィールなど、投稿でない x.com のページは入れない
            let path = "substr(i.url, 1, instr(i.url || '?', '?') - 1)"
            wheres.append("""
                i.site IN ('x.com', 'www.x.com', 'mobile.x.com', 'twitter.com', 'www.twitter.com', 'mobile.twitter.com')
                AND (\(path) GLOB '*/status/[0-9]*' OR \(path) GLOB '*/statuses/[0-9]*')
                """)
        case .collection(let id):
            wheres.append("i.id IN (SELECT item_id FROM item_collections WHERE collection_id = ?)")
            binds.append(.text(id))
        case .tag(let t):
            wheres.append("i.id IN (SELECT item_id FROM item_tags WHERE tag = ?)")
            binds.append(.text(t))
        }
        var from = "items i"
        let q = search.trimmingCharacters(in: .whitespacesAndNewlines)
        if !q.isEmpty {
            if q.count >= 3 {
                // trigram は 3 字以上にだけ効く。語全体を 1 つの句として探す
                from = "items_fts f JOIN items i ON i.rowid = f.rowid"
                wheres.append("items_fts MATCH ?")
                binds.append(.text("\"" + q.replacingOccurrences(of: "\"", with: "\"\"") + "\""))
            } else {
                // 2 字以下は題・URL・タグへの LIKE に落とす
                let like = "%" + escapeLike(q) + "%"
                wheres.append("""
                    (i.title LIKE ? ESCAPE '\\' OR i.url LIKE ? ESCAPE '\\'
                     OR i.id IN (SELECT item_id FROM item_tags WHERE tag LIKE ? ESCAPE '\\'))
                    """)
                binds += [.text(like), .text(like), .text(like)]
            }
        }
        let whereSQL = wheres.isEmpty ? "" : "WHERE " + wheres.joined(separator: " AND ")
        return ("FROM \(from) \(whereSQL)", binds)
    }

    private static let newestFirst = "ORDER BY julianday(i.created) DESC, i.id DESC"

    /// 絞り込みと検索の組み合わせで、新しい順に返す。
    public func items(filter: ItemFilter, search: String = "", limit: Int = 500, offset: Int = 0) throws -> [Item] {
        var (cond, binds) = Self.condition(filter, search)
        let sql = "SELECT \(Self.itemColumns) \(cond) \(Self.newestFirst) LIMIT ? OFFSET ?"
        binds += [.int(limit), .int(offset)]
        var rows = try db.query(sql, binds, Self.itemRow)
        let tags = try tagsFor(ids: rows.map(\.id))
        for i in rows.indices { rows[i].tags = tags[rows[i].id] ?? [] }
        return rows
    }

    /// 絞り込みに合う資料の ID だけを、`items` と同じ順で全部返す。
    /// 数万件を眺める画面は、並びをこれで決めて、見えているところの中身だけを `items(ids:)` で読む
    /// (OFFSET で奥を読むと、奥ほど遅くなる)。
    public func itemIDs(filter: ItemFilter, search: String = "") throws -> [String] {
        let (cond, binds) = Self.condition(filter, search)
        return try db.query("SELECT i.id \(cond) \(Self.newestFirst)", binds) { $0.text(0) ?? "" }
    }

    /// ID で中身を読む。順は渡した順。索引に無い ID は飛ばす。
    public func items(ids: [String]) throws -> [Item] {
        guard !ids.isEmpty else { return [] }
        let marks = ids.map { _ in "?" }.joined(separator: ",")
        let rows = try db.query("SELECT \(Self.itemColumns) FROM items i WHERE i.id IN (\(marks))", ids.map { .text($0) }, Self.itemRow)
        let tags = try tagsFor(ids: ids)
        var byID: [String: Item] = [:]
        for var r in rows { r.tags = tags[r.id] ?? []; byID[r.id] = r }
        return ids.compactMap { byID[$0] }
    }

    /// 索引に、カードの中身(cards)があるか。古い CLI が作った索引には無い
    public func hasCards() -> Bool {
        ((try? db.query("SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'cards'", []) { _ in true }) ?? []).first == true
    }

    /// X の投稿のカードの中身(資料の ID ごと)。
    public func cards(ids: [String]) throws -> [String: PostCard] {
        guard !ids.isEmpty else { return [:] }
        let marks = ids.map { _ in "?" }.joined(separator: ",")
        let rows = try db.query("SELECT item_id, text, images, quote_author, quote_text FROM cards WHERE item_id IN (\(marks))",
                                ids.map { .text($0) }) {
            ($0.text(0) ?? "", PostCard(text: $0.text(1) ?? "", images: Self.urls($0.text(2)), quoteAuthor: $0.text(3), quoteText: $0.text(4)))
        }
        return Dictionary(rows, uniquingKeysWith: { a, _ in a })
    }

    /// 画像のある投稿の、画像の URL(資料の ID ごと)。手元の写しのうち、残してよいものを決めるのに使う。
    public func cardImages() throws -> [String: [URL]] {
        let rows = try db.query("SELECT item_id, images FROM cards WHERE images <> '[]'", []) { ($0.text(0) ?? "", Self.urls($0.text(1))) }
        return Dictionary(rows, uniquingKeysWith: { a, _ in a })
    }

    private static func urls(_ json: String?) -> [URL] {
        guard let json, let list = try? JSONDecoder().decode([String].self, from: Data(json.utf8)) else { return [] }
        return list.compactMap(URL.init(string:))
    }

    /// 資料が入っているコレクションの ID(資料の ID ごと)。
    public func collectionIDs(itemIDs ids: [String]) throws -> [String: [String]] {
        guard !ids.isEmpty else { return [:] }
        let marks = ids.map { _ in "?" }.joined(separator: ",")
        let rows = try db.query("SELECT item_id, collection_id FROM item_collections WHERE item_id IN (\(marks)) ORDER BY collection_id",
                                ids.map { .text($0) }) { ($0.text(0) ?? "", $0.text(1) ?? "") }
        return Dictionary(grouping: rows, by: \.0).mapValues { $0.map(\.1) }
    }

    /// その場所のファイルを指す資料が、索引にあるか。問い合わせに失敗したときは「ある」を返す
    /// (読めなかったことを「載っていない」と取って、付け替えを外さないため)。
    public func hasItem(path: String) -> Bool {
        guard let rows = try? db.query("SELECT 1 FROM items WHERE path = ? LIMIT 1", [.text(path)], { $0.int(0) ?? 0 }) else { return true }
        return !rows.isEmpty
    }

    public func item(id: String) throws -> Item? {
        var rows = try db.query("SELECT \(Self.itemColumns) FROM items i WHERE i.id = ?", [.text(id)], Self.itemRow)
        guard var it = rows.first else { return nil }
        it.tags = try tagsFor(ids: [id])[id] ?? []
        rows = [it]
        return rows.first
    }

    static func escapeLike(_ s: String) -> String {
        s.replacingOccurrences(of: "\\", with: "\\\\")
            .replacingOccurrences(of: "%", with: "\\%")
            .replacingOccurrences(of: "_", with: "\\_")
    }

    static func itemRow(_ r: SQLiteDB.Row) -> Item {
        Item(
            id: r.text(0) ?? "", path: r.text(1) ?? "", type: r.text(2) ?? "clip", title: r.text(3) ?? "",
            url: r.text(4), site: r.text(5), status: r.text(6) ?? "inbox", created: r.text(7) ?? "",
            updated: r.text(8) ?? "", published: r.text(9), thumbnail: r.text(10), excerpt: r.text(11) ?? "",
            captureState: r.text(12), watchState: r.text(13), videoID: r.text(14), channelName: r.text(15),
            duration: r.int(16), shorts: (r.int(17) ?? 0) != 0, tags: [])
    }

    private func tagsFor(ids: [String]) throws -> [String: [String]] {
        guard !ids.isEmpty else { return [:] }
        let marks = ids.map { _ in "?" }.joined(separator: ",")
        let rows = try db.query("SELECT item_id, tag FROM item_tags WHERE item_id IN (\(marks)) ORDER BY tag",
                                ids.map { .text($0) }) { ($0.text(0) ?? "", $0.text(1) ?? "") }
        var out: [String: [String]] = [:]
        for (id, t) in rows { out[id, default: []].append(t) }
        return out
    }

    // MARK: サイドバー

    public func counts() throws -> Counts {
        var c = Counts()
        let rows = try db.query("""
            SELECT
              SUM(status = 'inbox'), COUNT(*),
              SUM(type = 'video' AND watch_state = 'unwatched' AND status = 'inbox'),
              SUM(type = 'video' AND watch_state = 'watched'),
              SUM(status = 'archived'),
              SUM(capture_state = 'failed')
            FROM items
            """, []) { r in (r.int(0), r.int(1), r.int(2), r.int(3), r.int(4), r.int(5)) }
        if let r = rows.first {
            c.inbox = r.0 ?? 0; c.all = r.1 ?? 0; c.unwatched = r.2 ?? 0
            c.watched = r.3 ?? 0; c.archived = r.4 ?? 0; c.captureFailed = r.5 ?? 0
        }
        c.conflicts = try db.query("SELECT COUNT(*) FROM conflicts", []) { $0.int(0) ?? 0 }.first ?? 0
        return c
    }

    public func tags() throws -> [(tag: String, count: Int)] {
        try db.query("SELECT tag, COUNT(*) FROM item_tags GROUP BY tag ORDER BY COUNT(*) DESC, tag", []) {
            ($0.text(0) ?? "", $0.int(1) ?? 0)
        }.map { (tag: $0.0, count: $0.1) }
    }

    public func collections() throws -> [CollectionRow] {
        let parents = try db.query("SELECT collection_id, parent_id FROM collection_parents", []) {
            ($0.text(0) ?? "", $0.text(1) ?? "")
        }
        var pmap: [String: [String]] = [:]
        for (c, p) in parents { pmap[c, default: []].append(p) }
        return try db.query("SELECT id, path, title, kind, \"order\", excerpt FROM collections ORDER BY \"order\", title", []) {
            CollectionRow(id: $0.text(0) ?? "", path: $0.text(1) ?? "", title: $0.text(2) ?? "", kind: $0.text(3) ?? "normal",
                          order: $0.int(4) ?? 0, parents: pmap[$0.text(0) ?? ""] ?? [], excerpt: $0.text(5) ?? "")
        }
    }

    /// コレクションごとの資料の数
    public func collectionCounts() throws -> [String: Int] {
        let rows = try db.query("""
            SELECT c.collection_id, COUNT(*) FROM item_collections c JOIN items i ON i.id = c.item_id GROUP BY c.collection_id
            """, []) { ($0.text(0) ?? "", $0.int(1) ?? 0) }
        return Dictionary(rows, uniquingKeysWith: { a, _ in a })
    }

    /// スクラップブックは入れない(サイドバーでは別の節に出す)。複数の親を持つコレクションは、それぞれの親の下に出す。親の見つからないものはルートに置く。
    public func collectionTree() throws -> [CollectionNode] {
        Self.tree(from: try collections().filter { $0.kind != "scrapbook" })
    }

    static func tree(from rows: [CollectionRow]) -> [CollectionNode] {
        let ids = Set(rows.map(\.id))
        var kids: [String: [CollectionRow]] = [:]
        var roots: [CollectionRow] = []
        for r in rows {
            let ps = r.parents.filter { ids.contains($0) && $0 != r.id }
            if ps.isEmpty { roots.append(r) }
            for p in ps { kids[p, default: []].append(r) }
        }
        func build(_ r: CollectionRow, _ trail: [String]) -> CollectionNode {
            let here = trail + [r.id]
            // 親子が輪になっていても止まるように、辿った道に自分がいたら子を持たせない
            let cs = (kids[r.id] ?? []).filter { !here.contains($0.id) }.map { build($0, here) }
            return CollectionNode(collection: r, children: cs.isEmpty ? nil : cs, path: here)
        }
        return roots.map { build($0, []) }
    }

    public func conflicts() throws -> [ConflictRow] {
        try db.query("SELECT id, kind, paths, detail FROM conflicts ORDER BY kind, id", []) {
            ConflictRow(itemID: $0.text(0), kind: $0.text(1) ?? "", paths: $0.text(2) ?? "", detail: $0.text(3) ?? "")
        }
    }

    /// 本文の取得に失敗している資料(新しい順)。
    public func captureFailed(limit: Int = 100) throws -> [Item] {
        try db.query("SELECT \(Self.itemColumns) FROM items i WHERE i.capture_state = 'failed' ORDER BY julianday(i.created) DESC, i.id DESC LIMIT ?",
                     [.int(limit)], Self.itemRow)
    }
}
