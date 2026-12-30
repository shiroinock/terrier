import Foundation

/// 開いた保管庫の中身を、画面に出す形にしたもの。メモリーにだけ持つ(`Codable` にしない)。
///
/// nou の記録は、新しい形(`item`)と古い形(`folder`・`clip`・`note`)が混ざっている。フォルダとの関係も、
/// 関係の記録(`item_relation`)と、資料の中の古い書き方(`parent_id`・`folder_ids`)の 2 通りがある。
/// 同じ組に両方あれば、関係の記録を使う。どれをフォルダと見るか・どこに入れるか・並びは、nou の画面と同じにする。
public struct VaultLibrary: Sendable {
    /// `Codable` は、暗号化した書きかけ(`VaultDraft.sealed`)のためだけ
    public struct Picture: Hashable, Codable, Sendable {
        public let id, filename, contentType, nonce: String
    }

    public struct Entry: Identifiable, Sendable {
        public let id: String
        public let title: String
        public let markdown: String
        public let url: String?
        public let tags: [String]
        public let pictures: [Picture]
        /// フォルダとして開ける:フォルダの印があるか、ほかの資料を中に持っている
        public fileprivate(set) var isFolder: Bool
        /// フォルダの印がある(無いものは、フォルダであると同時に、普通の資料でもある)
        public let isCollection: Bool
        public let created, updated: String
        /// 別の Mac でも同時に直された版がある
        public let hasOtherVersions: Bool
        /// 画面に出した時点の、版の全部。消す・選ぶ・外に出すとき、いまも同じかを照らす
        let heads: [VaultStore.Dot]
    }

    /// 同時に直された版の 1 つ
    public struct Choice: Identifiable, Sendable {
        public let id: VaultStore.Dot
        public let at: String
        /// 消した版なら nil
        public let entry: Entry?
    }

    /// フォルダの中での置き方
    public struct Placement: Hashable, Sendable {
        public let id: String
        public let archived: Bool
    }

    public private(set) var entries: [String: Entry] = [:]
    /// フォルダの ID → 中のもの(置いた順)
    public private(set) var children: [String: [Placement]] = [:]
    public private(set) var parents: [String: [String]] = [:]
    /// フォルダの木:フォルダの ID → すぐ下のフォルダ(並びの順)。アーカイブした置き場所は `children` にだけ出る
    public private(set) var folders: [String: [String]] = [:]
    /// 木の上での親
    public private(set) var folderParents: [String: [String]] = [:]
    /// 本文の中のリンク(`nou://item/<ID>`)で指しているもの
    public private(set) var references: [String: [String]] = [:]
    /// 中身の形が分からなかった記録の ID。飛ばさずに数えて見せる
    public private(set) var unknown: [String] = []

    /// 版が 2 つ以上あるもの(資料の ID → 版)
    public private(set) var choices: [String: [Choice]] = [:]

    public init(_ contents: VaultStore.Contents) {
        var live: [String: [String: Any]] = [:], relations: [(id: String, j: [String: Any])] = [], types: [String: String] = [:]
        for (id, r) in contents.records {
            // 新しいほうが消した印でも、直した版が残っていれば出す(どちらにするかは人が決める)
            guard let v = ([r.current] + r.others).first(where: { $0.plaintext != nil }), let d = v.plaintext else { continue }
            guard let j = (try? JSONSerialization.jsonObject(with: d)) as? [String: Any] else { unknown.append(id); continue }
            switch v.type {
            case "item", "folder", "clip", "note":
                live[id] = j
                types[id] = v.type
            case "item_relation": relations.append((id, j))
            // 画面に出さないもの:分類の決まり・nou の移し替えの控え。暗号文はそのまま残す
            case "classification_rule", "item_convergence_backup": break
            default: unknown.append(id)
            }
        }
        for (id, j) in live {
            let r = contents.records[id]!
            entries[id] = Self.entry(id, types[id]!, j, r)
            guard !r.others.isEmpty else { continue }
            choices[id] = ([r.current] + r.others).map { v in
                Choice(id: v.dot, at: v.at, entry: v.plaintext.flatMap { (try? JSONSerialization.jsonObject(with: $0)) as? [String: Any] }.map { Self.entry(id, v.type, $0, r) })
            }
        }

        // 同じ順番・同じ名前のときに毎回同じ並びになるように、新しいものから見る(nou と同じ順)
        func newest(_ a: String, _ b: String) -> Bool {
            let x = contents.records[a]?.current.at ?? "", y = contents.records[b]?.current.at ?? ""
            return x == y ? a < b : x > y
        }
        let ids = live.keys.sorted(by: newest)
        let rank = Dictionary(uniqueKeysWithValues: ids.enumerated().map { ($1, $0) })

        struct Edge: Hashable { let from, to: String }
        struct Contains { let edge: Edge; let position: Double?; let archived: Bool }
        // 親が見当たらないものも、ここでは残す(どこに出すかを決めるのに使う)
        var all: [Contains] = [], explicit: Set<Edge> = [], pointed: Set<Edge> = []
        for (_, j) in relations.sorted(by: { newest($0.id, $1.id) }) {
            guard let from = j["source_item_id"] as? String, let to = j["target_item_id"] as? String, live[to] != nil, from != to else { continue }
            switch j["relation_type"] as? String {
            case "contains":
                explicit.insert(Edge(from: from, to: to))
                all.append(Contains(edge: Edge(from: from, to: to), position: Self.number(j["position"]), archived: j["status"] as? String == "archived"))
            case "references" where live[from] != nil: if pointed.insert(Edge(from: from, to: to)).inserted { references[from, default: []].append(to) }
            default: break
            }
        }
        // 関係の記録が消してあっても、古い書き方が残っていれば出す(nou は、外すときに資料のほうも書き直す)
        for id in ids {
            for o in Self.oldPlacements(types[id]!, live[id]!) where live[o.parent] != nil && o.parent != id && !explicit.contains(Edge(from: o.parent, to: id)) {
                all.append(Contains(edge: Edge(from: o.parent, to: id), position: o.order, archived: o.archived))
            }
        }
        // 印が無くても、中に何かを持っていればフォルダ
        for c in all where live[c.edge.from] != nil { entries[c.edge.from]!.isFolder = true }

        let names = ids.reduce(into: [String: String]()) { $0[$1] = Self.name(types[$1]!, live[$1]!) }
        let siblings = ids.reduce(into: [String: Double]()) { $0[$1] = Self.number(live[$1]!["sibling_order"]) ?? Self.number(live[$1]!["collection_order"]) }
        // 言葉の並びは、nou と同じく日本語の決まりで(OS の言語で変えない)
        let ja = Locale(identifier: "ja")
        func sorted(_ list: [(id: String, order: Double)], by names: [String: String], then rank: [String: Int]) -> [String] {
            list.sorted { a, b in
                if a.order != b.order { return a.order < b.order }
                switch names[a.id]!.compare(names[b.id]!, locale: ja) {
                case .orderedAscending: return true
                case .orderedDescending: return false
                case .orderedSame: return rank[a.id]! < rank[b.id]!
                }
            }.map(\.id)
        }
        // 一覧では、題の無い資料(フォルダでないもの)を先に置く。木では「名称未設定」として並べる
        let listed = names.merging(ids.filter { types[$0] != "folder" && !entries[$0]!.isCollection && (live[$0]!["title"] as? String ?? "").isEmpty }.map { ($0, "") }) { $1 }
        let later = rank.merging(ids.filter { types[$0] == "folder" }.map { ($0, rank[$0]! + ids.count) }) { $1 }
        let last = Double.greatestFiniteMagnitude

        // 置き場所:同じ組は 1 つにする
        var first: [Edge: Contains] = [:]
        for c in all where live[c.edge.from] != nil && first[c.edge] == nil { first[c.edge] = c }
        for (from, list) in Dictionary(grouping: first.values, by: \.edge.from) {
            let order = sorted(list.map { ($0.edge.to, $0.position ?? (entries[$0.edge.to]!.isCollection ? siblings[$0.edge.to] : nil) ?? last) }, by: listed, then: later)
            children[from] = order.map { Placement(id: $0, archived: first[Edge(from: from, to: $0)]!.archived) }
        }
        for e in first.keys { parents[e.to, default: []].append(e.from) }
        parents = parents.mapValues { l in sorted(l.map { ($0, 0) }, by: names, then: rank) }
        references = references.mapValues { l in sorted(l.map { ($0, 0) }, by: names, then: rank) }
        unknown.sort()

        // フォルダの木:アーカイブしていない置き場所の全部。1 つも無ければ、資料の中の古い書き方の、初めの 1 つ
        let active = Dictionary(grouping: all.filter { !$0.archived }, by: \.edge.to)
        var top: [String] = [], lost: [String] = []
        for id in ids where entries[id]!.isFolder {
            let mine = active[id] ?? []
            var up: [String] = []
            for c in mine where live[c.edge.from] != nil && !up.contains(c.edge.from) { up.append(c.edge.from) }
            if up.isEmpty, mine.isEmpty, let old = Self.oldParents(types[id]!, live[id]!).first {
                if live[old] != nil, old != id { up = [old] } else { lost.append(id) }
            } else if up.isEmpty { if mine.isEmpty { top.append(id) } else { lost.append(id) } }
            if !up.isEmpty { folderParents[id] = up }
            for p in up { folders[p, default: []].append(id) }
        }
        folders = folders.reduce(into: [:]) { out, f in out[f.key] = sorted(f.value.map { ($0, first[Edge(from: f.key, to: $0)]?.position ?? siblings[$0] ?? last) }, by: names, then: rank) }
        func tops(_ l: [String]) -> [String] { sorted(l.map { ($0, siblings[$0] ?? last) }, by: names, then: rank) }
        // 親が見当たらないフォルダと、輪になっていて上から行き着けないフォルダは、nou では見えない。ここでは、いちばん上のうしろに出す
        roots = tops(top) + tops(lost)
        var seen = Set<String>()
        func walk(_ id: String) { if seen.insert(id).inserted { (folders[id] ?? []).forEach(walk) } }
        roots.forEach(walk)
        for id in tops(ids.filter { entries[$0]!.isFolder }) where !seen.contains(id) { roots.append(id); walk(id) }
    }

    /// 並べるときの名前
    private static func name(_ type: String, _ j: [String: Any]) -> String {
        (j[type == "folder" ? "name" : "title"] as? String).flatMap { $0.isEmpty ? nil : $0 } ?? "名称未設定"
    }

    /// 数でないもの(真偽も)は、無いものとする
    static func number(_ v: Any?) -> Double? {
        guard let n = v as? NSNumber, CFGetTypeID(n) != CFBooleanGetTypeID() else { return nil }
        return n.doubleValue
    }

    private static func entry(_ id: String, _ type: String, _ j: [String: Any], _ r: VaultStore.Record) -> Entry {
        func text(_ k: String) -> String? { (j[k] as? String).flatMap { $0.isEmpty ? nil : $0 } }
        let url = text("url"), flag = j["is_collection"] as? Bool
        return Entry(
            id: id, title: text(type == "folder" ? "name" : "title") ?? url ?? "名称未設定",
            markdown: text(type == "clip" ? "note" : "markdown") ?? "", url: url,
            tags: ((j["tags"] as? [[String: Any]]) ?? []).compactMap { $0["name"] as? String },
            pictures: ((j["attachments"] as? [[String: Any]]) ?? []).enumerated().compactMap { i, a in
                picture(a).map { ((a["position"] as? Double) ?? Double(i + 1), $0) }
            }.sorted { $0.0 < $1.0 }.map(\.1),
            isFolder: type == "folder" || flag == true, isCollection: flag ?? (type == "folder"),
            created: text("created_at") ?? r.current.at, updated: text("updated_at") ?? r.current.at,
            hasOtherVersions: !r.others.isEmpty, heads: r.heads)
    }

    static func picture(_ a: [String: Any]) -> Picture? {
        guard let id = a["id"] as? String, let name = a["filename"] as? String, let kind = a["content_type"] as? String, let nonce = a["nonce"] as? String else { return nil }
        return Picture(id: id, filename: name, contentType: kind, nonce: nonce)
    }

    /// 資料の中に書いてある、古い書き方の「入っているフォルダ」
    static func oldPlacements(_ type: String, _ j: [String: Any]) -> [(parent: String, archived: Bool, order: Double)] {
        let states = j["placement_states"] as? [String: Any] ?? [:]
        return oldParents(type, j).enumerated().map { i, parent in
            let state = states[parent] as? [String: Any] ?? [:]
            // 置き場所ごとの印の欄があれば、それだけを見る
            let status = (state["status"] ?? j["status"]) as? String
            return (parent, status == "archived", (type == "folder" ? number(j["sibling_order"]) : nil) ?? Double(i + 1))
        }
    }

    private static func oldParents(_ type: String, _ j: [String: Any]) -> [String] {
        type == "folder" ? [j["parent_id"] as? String].compactMap { $0 }.filter { !$0.isEmpty } : (j["folder_ids"] as? [Any] ?? []).compactMap { $0 as? String }
    }

    /// そのフォルダと、その下のフォルダの全部(フォルダを自分の下に入れないため)
    public func under(_ id: String) -> Set<String> {
        var seen: Set<String> = [], next = [id]
        while let f = next.popLast() { if seen.insert(f).inserted { next += (children[f] ?? []).map(\.id) } }
        return seen
    }

    /// いちばん上のフォルダ
    public private(set) var roots: [String] = []

    /// どのフォルダにも入っていないもの。印の無いフォルダは、資料でもあるので、ここにも出す
    public var loose: [Entry] {
        entries.values.filter { !$0.isCollection && parents[$0.id] == nil }.sorted { ($0.created, $0.id) > ($1.created, $1.id) }
    }

    public var tags: [String: Int] { entries.values.reduce(into: [:]) { n, e in for t in Set(e.tags) { n[t, default: 0] += 1 } } }

    public func tagged(_ tag: String) -> [Entry] {
        entries.values.filter { $0.tags.contains(tag) }.sorted { ($0.updated, $0.id) > ($1.updated, $1.id) }
    }

    /// 題・URL・本文・タグに、すべての語を含むもの
    public func search(_ query: String) -> [Entry] {
        let words = query.split(whereSeparator: \.isWhitespace).map(String.init)
        guard !words.isEmpty else { return [] }
        return entries.values.filter { e in
            let all = [e.title, e.url ?? "", e.markdown] + e.tags
            return words.allSatisfy { w in all.contains { $0.localizedStandardContains(w) } }
        }.sorted { ($0.updated, $0.id) > ($1.updated, $1.id) }
    }
}
