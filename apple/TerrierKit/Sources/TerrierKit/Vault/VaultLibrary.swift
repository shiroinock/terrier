import Foundation

/// 開いた保管庫の中身を、画面に出す形にしたもの。メモリーにだけ持つ(`Codable` にしない)。
///
/// nou の記録は、新しい形(`item`)と古い形(`folder`・`clip`・`note`)が混ざっている。フォルダとの関係も、
/// 関係の記録(`item_relation`)と、資料の中の古い書き方(`parent_id`・`folder_ids`)の 2 通りがある。
/// 同じ組に両方あれば、関係の記録を使う。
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
        public let isFolder: Bool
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
        fileprivate let order: Double
    }

    public private(set) var entries: [String: Entry] = [:]
    /// フォルダの ID → 中のもの(置いた順)
    public private(set) var children: [String: [Placement]] = [:]
    public private(set) var parents: [String: [String]] = [:]
    /// 本文の中のリンク(`nou://item/<ID>`)で指しているもの
    public private(set) var references: [String: [String]] = [:]
    /// 中身の形が分からなかった記録の ID。飛ばさずに数えて見せる
    public private(set) var unknown: [String] = []

    /// 版が 2 つ以上あるもの(資料の ID → 版)
    public private(set) var choices: [String: [Choice]] = [:]

    public init(_ contents: VaultStore.Contents) {
        var live: [String: [String: Any]] = [:], relations: [[String: Any]] = [], types: [String: String] = [:]
        for (id, r) in contents.records {
            // 新しいほうが消した印でも、直した版が残っていれば出す(どちらにするかは人が決める)
            guard let v = ([r.current] + r.others).first(where: { $0.plaintext != nil }), let d = v.plaintext else { continue }
            guard let j = (try? JSONSerialization.jsonObject(with: d)) as? [String: Any] else { unknown.append(id); continue }
            switch v.type {
            case "item", "folder", "clip", "note":
                live[id] = j
                types[id] = v.type
            case "item_relation": relations.append(j)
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

        struct Edge: Hashable { let from, to: String }
        var contains: [Edge: Placement] = [:]
        for j in relations {
            guard let from = j["source_item_id"] as? String, let to = j["target_item_id"] as? String, live[from] != nil, live[to] != nil, from != to else { continue }
            switch j["relation_type"] as? String {
            case "contains": contains[Edge(from: from, to: to)] = Placement(id: to, archived: j["status"] as? String == "archived", order: j["position"] as? Double ?? .greatestFiniteMagnitude)
            case "references": references[from, default: []].append(to)
            default: break
            }
        }
        // 関係の記録が消してあっても、古い書き方が残っていれば出す。nou の画面も同じ動き(nou は、外すときに資料のほうも書き直す)
        for (id, j) in live {
            for o in Self.oldPlacements(types[id]!, j) where live[o.parent] != nil && o.parent != id && contains[Edge(from: o.parent, to: id)] == nil {
                contains[Edge(from: o.parent, to: id)] = Placement(id: id, archived: o.archived, order: o.order)
            }
        }
        for (e, p) in contains {
            children[e.from, default: []].append(p)
            parents[e.to, default: []].append(e.from)
        }
        let titles = entries.mapValues(\.title)
        func before(_ a: String, _ b: String) -> Bool {
            switch titles[a, default: ""].localizedStandardCompare(titles[b, default: ""]) {
            case .orderedAscending: return true
            case .orderedDescending: return false
            case .orderedSame: return a < b
            }
        }
        children = children.mapValues { $0.sorted { $0.order != $1.order ? $0.order < $1.order : before($0.id, $1.id) } }
        parents = parents.mapValues { $0.sorted(by: before) }
        references = references.mapValues { Array(Set($0)).sorted(by: before) }
        unknown.sort()
        let up = parents, all = entries
        roots = entries.values.filter { $0.isFolder && !(up[$0.id] ?? []).contains { all[$0]?.isFolder == true } }.map(\.id).sorted(by: before)
        // 輪になっていて、上から行き着けないフォルダも見えるようにする
        var seen = Set<String>()
        func walk(_ id: String) { if seen.insert(id).inserted { for c in children[id] ?? [] where entries[c.id]?.isFolder == true { walk(c.id) } } }
        roots.forEach(walk)
        for id in entries.values.filter(\.isFolder).map(\.id).sorted(by: before) where !seen.contains(id) { roots.append(id); walk(id) }
    }

    private static func entry(_ id: String, _ type: String, _ j: [String: Any], _ r: VaultStore.Record) -> Entry {
        func text(_ k: String) -> String? { (j[k] as? String).flatMap { $0.isEmpty ? nil : $0 } }
        let url = text("url")
        return Entry(
            id: id, title: text(type == "folder" ? "name" : "title") ?? url ?? "名称未設定",
            markdown: text(type == "clip" ? "note" : "markdown") ?? "", url: url,
            tags: ((j["tags"] as? [[String: Any]]) ?? []).compactMap { $0["name"] as? String },
            pictures: ((j["attachments"] as? [[String: Any]]) ?? []).enumerated().compactMap { i, a in
                picture(a).map { ((a["position"] as? Double) ?? Double(i + 1), $0) }
            }.sorted { $0.0 < $1.0 }.map(\.1),
            isFolder: type == "folder" ? (j["is_collection"] as? Bool ?? true) : (j["is_collection"] as? Bool ?? false),
            created: text("created_at") ?? r.current.at, updated: text("updated_at") ?? r.current.at,
            hasOtherVersions: !r.others.isEmpty, heads: r.heads)
    }

    static func picture(_ a: [String: Any]) -> Picture? {
        guard let id = a["id"] as? String, let name = a["filename"] as? String, let kind = a["content_type"] as? String, let nonce = a["nonce"] as? String else { return nil }
        return Picture(id: id, filename: name, contentType: kind, nonce: nonce)
    }

    /// 資料の中に書いてある、古い書き方の「入っているフォルダ」
    static func oldPlacements(_ type: String, _ j: [String: Any]) -> [(parent: String, archived: Bool, order: Double)] {
        let old = type == "folder" ? [j["parent_id"] as? String].compactMap { $0 } : (j["folder_ids"] as? [String]) ?? []
        let states = j["placement_states"] as? [String: [String: Any]] ?? [:]
        return old.enumerated().map { i, parent in
            let status = states[parent]?["status"] as? String ?? j["status"] as? String
            return (parent, status == "archived", (type == "folder" ? j["sibling_order"] as? Double : nil) ?? Double(i + 1))
        }
    }

    /// そのフォルダと、その下のフォルダの全部(フォルダを自分の下に入れないため)
    public func under(_ id: String) -> Set<String> {
        var seen: Set<String> = [], next = [id]
        while let f = next.popLast() { if seen.insert(f).inserted { next += (children[f] ?? []).map(\.id) } }
        return seen
    }

    /// いちばん上のフォルダ
    public private(set) var roots: [String] = []

    /// どのフォルダにも入っていないもの
    public var loose: [Entry] {
        entries.values.filter { e in !e.isFolder && !(parents[e.id] ?? []).contains { entries[$0]?.isFolder == true } }.sorted { ($0.created, $0.id) > ($1.created, $1.id) }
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
