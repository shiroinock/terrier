import CryptoKit
import Foundation

public enum VaultEditError: Error, Equatable {
    case empty              // 題も URL も本文も画像も無い
    case cycle              // フォルダを、自分の下のフォルダに入れようとした
    case notEmpty           // 中身のあるフォルダは消せない
    case changed            // 画面に出したあとに、別の Mac で直された
    case notSealed          // 取り込みを、まだ確定していない
    case badPicture
    case pictureMissing     // 画像を開けないので、外に出せない
    case isFolder
    case pictureGone(String) // 書いているあいだに、別の Mac で画像が捨てられた
}

/// 書きかけの資料。元の中身も一緒に持つので、書いているあいだに別の Mac の直しが届いても、何から直したかが分かる。
/// `Codable` は、閉じるときに保管庫の鍵で暗号化して控えるため(`sealed`)だけに使う。
public struct VaultDraft: Codable, Equatable, Sendable {
    public struct NewPicture: Codable, Equatable, Identifiable, Sendable {
        public let id, filename, contentType: String
        public let data: Data

        static let limit = 10 << 20
        static let kinds = ["image/jpeg": "jpg", "image/png": "png", "image/webp": "webp", "image/gif": "gif", "image/avif": "avif"]

        /// 種類は、名前ではなく中身の先頭で決める
        public init(filename: String, data: Data) throws {
            guard !data.isEmpty, data.count <= Self.limit, let kind = Self.kind(data) else { throw VaultEditError.badPicture }
            (id, self.filename, contentType, self.data) = (UUID().uuidString.lowercased(), filename, kind, data)
        }

        private static func kind(_ d: Data) -> String? {
            let b = [UInt8](d.prefix(12)), brand = String(decoding: b.dropFirst(8), as: UTF8.self)
            if b.starts(with: [0xff, 0xd8, 0xff]) { return "image/jpeg" }
            if b.starts(with: [0x89, 0x50, 0x4e, 0x47]) { return "image/png" }
            if b.starts(with: Array("GIF8".utf8)) { return "image/gif" }
            if b.starts(with: Array("RIFF".utf8)), brand == "WEBP" { return "image/webp" }
            if b.dropFirst(4).starts(with: Array("ftyp".utf8)), ["avif", "avis"].contains(brand) { return "image/avif" }
            return nil
        }
    }

    public let id: String
    public let isNew, isFolder: Bool
    public var title = "", url = "", markdown = ""
    public var tags: [String] = [], folders: [String] = []
    /// 前からある画像。外すと、暗号文は次の詰め直しで消える
    public var pictures: [VaultLibrary.Picture] = []
    public var added: [NewPicture] = []

    fileprivate var replaces: [VaultStore.Dot] = []
    fileprivate var base: Data?
    fileprivate var type = "item"
    fileprivate var before: [String] = []
    /// 書き始めたときから見当たらなかった画像
    fileprivate var absent: [String] = []
    /// 書きかけどうしを見分ける印
    public private(set) var token = UUID()

    /// 新しい資料・フォルダ
    public init(folder: Bool, in parent: String?) {
        (id, isNew, isFolder) = (UUID().uuidString.lowercased(), true, folder)
        folders = parent.map { [$0] } ?? []
    }

    /// いまある資料を直す。版が 2 つあるものは、先にどちらかを選ぶ
    init?(_ id: String, _ contents: VaultStore.Contents, _ library: VaultLibrary) {
        guard let e = library.entries[id], !e.hasOtherVersions, let v = contents.records[id]?.current, let d = v.plaintext,
              let j = (try? JSONSerialization.jsonObject(with: d)) as? [String: Any] else { return nil }
        (self.id, isNew, isFolder) = (id, false, e.isFolder)
        title = j[v.type == "folder" ? "name" : "title"] as? String ?? ""
        (url, markdown, tags, pictures) = (e.url ?? "", e.markdown, e.tags, e.pictures)
        folders = library.parents[id] ?? []
        (replaces, base, type, before) = (e.heads, d, v.type, folders)
    }

    /// この書きかけは、もう保存されている(保存の途中で閉じて、控えだけが残った)
    public func isSaved(in contents: VaultStore.Contents) -> Bool {
        guard let r = contents.records[id] else { return false }
        return ([r.current] + r.others).contains { $0.plaintext.flatMap { (try? JSONSerialization.jsonObject(with: $0)) as? [String: Any] }?[Self.mark] as? String == token.uuidString }
    }
    fileprivate static let mark = "terrier_save"

    // MARK: 閉じるときの控え

    private static let sealName = "draft"
    public func sealed(_ key: VaultKey) throws -> Data { try key.sealFile(JSONEncoder().encode(self), name: Self.sealName) }
    public init(sealed: Data, key: VaultKey) throws { self = try JSONDecoder().decode(Self.self, from: key.openFile(sealed, name: Self.sealName)) }
}

/// 保管庫に足す・直す・消す。1 回の操作は 1 つの変更として書くので、途中までだけ入ることは無い。
/// いつも開き直した中身(`contents`)を渡す。
public struct VaultEditor: Sendable {
    let store: VaultStore
    let key: VaultKey
    let writer: VaultStore.Writer

    public init(store: VaultStore, key: VaultKey, writer: VaultStore.Writer) { (self.store, self.key, self.writer) = (store, key, writer) }

    public func draft(_ id: String, _ contents: VaultStore.Contents) throws -> VaultDraft {
        guard var d = VaultDraft(id, contents, VaultLibrary(contents)) else { throw VaultEditError.changed }
        d.absent = d.pictures.map(\.id).filter(store.lacksBlob)
        return d
    }

    /// - Returns: 別の Mac でも直されていて、版が 2 つになったら true
    @discardableResult
    public func save(_ d: VaultDraft, now: Date = Date(), after contents: VaultStore.Contents) throws -> Bool {
        guard !contents.needsSealing else { throw VaultEditError.notSealed }
        func trim(_ s: String) -> String { s.trimmingCharacters(in: .whitespacesAndNewlines) }
        guard !(trim(d.title).isEmpty && trim(d.url).isEmpty && trim(d.markdown).isEmpty && d.pictures.isEmpty && d.added.isEmpty) else { throw VaultEditError.empty }
        let library = VaultLibrary(contents), when = VaultStore.stamp(now)
        // どの資料もフォルダになれるので、印の無いものも見る。前からある輪は、ほかの所を直すのを妨げない
        if !library.under(d.id).isDisjoint(with: Set(d.folders).subtracting(d.before)) { throw VaultEditError.cycle }

        var j = (d.base.flatMap { try? JSONSerialization.jsonObject(with: $0) } as? [String: Any]) ?? [:]
        let old = VaultLibrary.oldPlacements(d.type, j)
        // 古い形の記録は、nou と同じく、直したときに新しい形へ替える。知らない項目は残す
        if d.type == "folder" {
            j["collection_order"] = VaultLibrary.number(j["sibling_order"]) ?? VaultLibrary.number(j["collection_order"]) ?? NSNull()
            // 古い形のフォルダは、印が無くてもフォルダ。新しい形では印だけが頼りなので、いつも付ける(nou の移し替えと同じ)
            j["is_collection"] = true
            for k in ["name", "sibling_order"] { j[k] = nil }
        } else if d.type == "clip" { j["note"] = nil }
        // 入っているフォルダは、関係の記録で持つ。まだ届いていないかもしれないフォルダは、消さずに残す
        j["parent_id"] = nil
        let unseen = old.map(\.parent).filter { library.entries[$0] == nil }
        j["folder_ids"] = unseen.isEmpty ? nil : unseen
        func orNull(_ s: String) -> Any { trim(s).isEmpty ? NSNull() : s }
        j["title"] = orNull(trim(d.title))
        j["url"] = orNull(trim(d.url))
        j["markdown"] = orNull(d.markdown)
        j["tags"] = tags(d.tags, j["tags"], contents)
        j["item_schema_version"] = 1
        if d.isNew {
            j["is_collection"] = d.isFolder
            j["collection_order"] = NSNull()
            j["created_at"] = when
        }
        if j["collection_kind"] == nil { j["collection_kind"] = j["is_collection"] as? Bool == true ? "normal" : NSNull() }
        j["updated_at"] = when
        j[VaultDraft.mark] = d.token.uuidString

        // 書いているあいだに別の Mac で外され、捨てられた画像を、あるように書かない(前から見当たらないものは、そのまま残す)
        if let lost = d.pictures.first(where: { store.lacksBlob($0.id) && !d.absent.contains($0.id) }) { throw VaultEditError.pictureGone(lost.filename) }
        // 画像:形の分からないものは残す
        let keep = Set(d.pictures.map(\.id))
        var pictures = (j["attachments"] as? [[String: Any]] ?? []).filter { a in VaultLibrary.picture(a).map { keep.contains($0.id) } ?? true }
        var position = pictures.compactMap { $0["position"] as? Int }.max() ?? pictures.count
        var blobs: [VaultStore.Blob] = [], placed: [String] = []
        do {
            for p in d.added {
                // 前の保存が途中で止まっていても重ならないように、置くたびに新しい ID にする
                let id = UUID().uuidString.lowercased(), box = try key.sealAttachment(id: id, itemID: d.id, plaintext: p.data)
                try store.writeBlob(box.ciphertext, id: id)
                placed.append(id)
                position += 1
                pictures.append(["id": id, "filename": p.filename, "content_type": p.contentType, "byte_size": p.data.count, "position": position, "owner_token": key.ownerToken(itemID: d.id),
                                 "nonce": box.nonce, "source_url": NSNull(), "sha256": SHA256.hash(data: p.data).map { String(format: "%02x", $0) }.joined(), "created_at": when])
                blobs.append(.init(id: id, byteSize: box.ciphertext.count, itemID: d.id))
            }
            j["attachments"] = pictures

            var drafts = [VaultStore.Draft(id: d.id, type: "item", plaintext: try JSONSerialization.data(withJSONObject: j), replaces: d.replaces)]
            drafts += try relations(of: d, old: old, library, contents, now)
            try store.write(drafts, blobs: blobs, by: writer, at: now, after: contents, key: key)
        } catch {
            placed.forEach(store.discardUnusedBlob)
            throw error
        }
        return Set(contents.records[d.id]?.heads ?? []) != Set(d.replaces)
    }

    public func delete(_ e: VaultLibrary.Entry, now: Date = Date(), after contents: VaultStore.Contents) throws {
        try check(e, contents)
        try remove(e.id, contents, now)
    }

    /// 同時に直された版から 1 つを選ぶ
    public func choose(_ c: VaultLibrary.Choice, of e: VaultLibrary.Entry, now: Date = Date(), after contents: VaultStore.Contents) throws {
        try check(e, contents)
        guard let r = contents.records[e.id], let v = ([r.current] + r.others).first(where: { $0.dot == c.id }) else { throw VaultEditError.changed }
        guard let d = v.plaintext else { return try remove(e.id, contents, now) }
        // 本文のリンクの記録も、選んだ版の本文に合わせる
        let text = ((try? JSONSerialization.jsonObject(with: d)) as? [String: Any])?[v.type == "clip" ? "note" : "markdown"] as? String ?? ""
        let drafts = [VaultStore.Draft(id: e.id, type: v.type, plaintext: d, replaces: r.heads)] + (try links(e.id, text, VaultLibrary(contents), contents, now))
        try store.write(drafts, by: writer, at: now, after: contents, key: key)
    }

    // MARK: 外に出す

    /// 普通の資料として置き場に書き、書いたものが読めたら、保管庫からは消す。
    /// - Parameter stillOpen: 平文を書く直前に聞く。待っているあいだに保管庫が閉じられていたら、書かない
    /// - Returns: 書いたファイル(置き場からの相対パス)と、保管庫から消せたか
    public func takeOut(_ e: VaultLibrary.Entry, root: URL, now: Date = Date(), after contents: VaultStore.Contents, stillOpen: () -> Bool = { true }) throws -> (path: String, removed: Bool) {
        try check(e, contents)
        guard !e.isFolder else { throw VaultEditError.isFolder }
        // 画像が 1 枚でも開けなければ(形の分からない添付があっても)、何も書かない
        let raw = contents.records[e.id]?.current.plaintext.flatMap { (try? JSONSerialization.jsonObject(with: $0)) as? [String: Any] }?["attachments"] as? [Any] ?? []
        guard raw.count == e.pictures.count else { throw VaultEditError.pictureMissing }
        let pictures = try e.pictures.map { p -> (VaultLibrary.Picture, Data) in
            // 落ちてきていなければ、取り寄せを頼んで戻る(ここで待たない)
            guard store.hasBlob(p.id), let c = try? store.blob(p.id), let d = try? key.openAttachment(id: p.id, itemID: e.id, nonce: p.nonce, ciphertext: c) else { throw VaultEditError.pictureMissing }
            return (p, d)
        }
        guard stillOpen() else { throw VaultEditError.changed }
        let path = try PlainItem.write(e, pictures, root: root, now: now)
        do { try remove(e.id, contents, now) } catch { return (path, false) }
        // 書いているあいだに別の Mac の直しが届いていたら、保管庫にも残っている
        return (path, VaultLibrary(store.open(key, remembered: contents.clock)).entries[e.id] == nil)
    }

    // MARK: 内部

    /// 画面に出したときの版と、いまの版が同じか
    private func check(_ e: VaultLibrary.Entry, _ c: VaultStore.Contents) throws {
        guard !c.needsSealing else { throw VaultEditError.notSealed }
        guard let r = c.records[e.id], Set(r.heads) == Set(e.heads) else { throw VaultEditError.changed }
    }

    private struct Relation { let id, from, to, kind: String, archived: Bool, position: Any?, heads: [VaultStore.Dot] }

    /// 生きている関係の記録
    private func relations(_ c: VaultStore.Contents) -> [Relation] {
        c.records.compactMap { id, r in
            guard let v = ([r.current] + r.others).first(where: { $0.plaintext != nil }), v.type == "item_relation", let d = v.plaintext,
                  let j = (try? JSONSerialization.jsonObject(with: d)) as? [String: Any],
                  let from = j["source_item_id"] as? String, let to = j["target_item_id"] as? String, let kind = j["relation_type"] as? String else { return nil }
            return Relation(id: id, from: from, to: to, kind: kind, archived: j["status"] as? String == "archived", position: j["position"], heads: r.heads)
        }
    }

    private func gone(_ r: Relation) -> VaultStore.Draft { .init(id: r.id, type: "item_relation", plaintext: nil, replaces: r.heads) }

    private func remove(_ id: String, _ c: VaultStore.Contents, _ now: Date) throws {
        let l = VaultLibrary(c)
        guard l.entries[id]?.isFolder != true || (l.children[id] ?? []).isEmpty else { throw VaultEditError.notEmpty }
        guard let r = c.records[id] else { throw VaultEditError.changed }
        // 関係の記録は消さない:指す先が無いものは画面に出ず、別の Mac の直しを選んで戻したときに、元のフォルダに戻れる
        try store.write([.init(id: id, type: r.current.type, plaintext: nil, replaces: r.heads)], by: writer, at: now, after: c, key: key)
    }

    private func relations(of d: VaultDraft, old: [(parent: String, archived: Bool, order: Double)], _ l: VaultLibrary, _ c: VaultStore.Contents, _ now: Date) throws -> [VaultStore.Draft] {
        let have = relations(c)
        var out: [VaultStore.Draft] = []
        func kept(_ f: String) -> Bool { d.before.contains(f) && l.folderParents[d.id]?.contains(f) == true }
        // 外したフォルダだけを外し、足したフォルダだけを足す(書いているあいだに、別の Mac で足された・外されたものを戻さない)
        let inside = have.filter { $0.kind == "contains" && $0.to == d.id }
        out += inside.filter { d.before.contains($0.from) && !d.folders.contains($0.from) }.map(gone)
        for f in Set(d.folders).sorted() where l.entries[f] != nil && !inside.contains(where: { $0.from == f }) {
            let o = old.first { $0.parent == f }
            guard o != nil || !d.before.contains(f) else { continue }
            out.append(try relation(d.id, f, d.id, "contains", position: o.map { Int($0.order) } ?? NSNull(), archived: (o?.archived ?? false) && !kept(f), c, now))
        }
        // 古い書き方のおかげで、アーカイブしてあってもその下に見えているフォルダは、書き方を替えたあとも同じ所に見えるようにする
        for f in Set(d.folders).sorted() where kept(f) {
            let mine = inside.filter { $0.from == f }
            guard !mine.isEmpty, mine.allSatisfy(\.archived) else { continue }
            let new = try relation(d.id, f, d.id, "contains", position: mine[0].position ?? NSNull(), c, now)
            out += mine.filter { $0.id != new.id }.map(gone) + [new]
        }

        return out + (try links(d.id, d.markdown, l, c, now))
    }

    private func relation(_ owner: String, _ from: String, _ to: String, _ kind: String, position: Any = NSNull(), archived: Bool = false, _ c: VaultStore.Contents, _ now: Date) throws -> VaultStore.Draft {
        let id = key.relationID(owner: owner, source: from, target: to, type: kind)
        let j: [String: Any] = ["owner_item_id": owner, "source_item_id": from, "target_item_id": to, "relation_type": kind, "position": position,
                                "status": kind == "contains" ? (archived ? "archived" : "inbox") : NSNull(), "archived_at": archived ? VaultStore.stamp(now) : NSNull(),
                                "updated_at_ms": Int(now.timeIntervalSince1970 * 1000)]
        return .init(id: id, type: "item_relation", plaintext: try JSONSerialization.data(withJSONObject: j), replaces: c.records[id]?.heads ?? [])
    }

    /// 本文のリンクの記録を、本文に合わせる
    private func links(_ id: String, _ markdown: String, _ l: VaultLibrary, _ c: VaultStore.Contents, _ now: Date) throws -> [VaultStore.Draft] {
        let marks = markdown.components(separatedBy: "nou://item/").dropFirst().map { String($0.prefix { $0.isASCII && ($0.isLetter || $0.isNumber || $0 == "_" || $0 == "-") }) }
        let targets = Set(marks).filter { $0 != id && l.entries[$0] != nil }
        let pointing = relations(c).filter { $0.kind == "references" && $0.from == id }
        // 指す先がいま見えないだけのもの(消した・まだ届いていない)は、本文に残っていれば外さない
        return pointing.filter { !marks.contains($0.to) }.map(gone)
            + (try targets.sorted().filter { t in !pointing.contains { $0.to == t } }.map { try relation(id, id, $0, "references", c, now) })
    }

    /// 同じ名前のタグは、保管庫の中で同じ ID を使う
    private func tags(_ names: [String], _ mine: Any?, _ c: VaultStore.Contents) -> [[String: Any]] {
        let mine = mine as? [[String: Any]] ?? []
        let all = names.allSatisfy { n in mine.contains { $0["name"] as? String == n } } ? [] : c.records.values.compactMap(\.current.plaintext)
            .flatMap { ((try? JSONSerialization.jsonObject(with: $0)) as? [String: Any])?["tags"] as? [[String: Any]] ?? [] }
        return names.map { n in (mine + all).first { $0["name"] as? String == n } ?? ["id": UUID().uuidString.lowercased(), "name": n, "version": 1] }
            + mine.filter { !($0["name"] is String) }
    }
}

/// 保管庫から出した資料を、普通の資料のファイルにする
enum PlainItem {
    static func write(_ e: VaultLibrary.Entry, _ pictures: [(VaultLibrary.Picture, Data)], root: URL, now: Date) throws -> String {
        let fm = FileManager.default
        var isDir: ObjCBool = false
        // 無くなった置き場を、空のフォルダで作り直さない
        guard fm.fileExists(atPath: root.path, isDirectory: &isDir), isDir.boolValue else { throw ScrapbookError.noRoot }
        let iso = ISO8601DateFormatter(), fine = ISO8601DateFormatter()
        fine.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        let created = fine.date(from: e.created) ?? iso.date(from: e.created) ?? now
        let id = ULID.make(now), slug = FileSlug.make(e.title), type = e.url == nil ? "note" : "clip", stem = id + (slug.isEmpty ? "" : "-" + slug)
        let dir = "items/\(type)/" + ItemStore.iso(created).prefix(7).replacingOccurrences(of: "-", with: "/")
        let file = try ItemStore.resolve(root: root, path: "\(dir)/\(stem).md"), folder = try ItemStore.resolve(root: root, path: "\(dir)/\(stem)")

        var names: [String] = []
        for (p, _) in pictures {
            let base = FileSlug.make((p.filename as NSString).deletingPathExtension), ext = VaultDraft.NewPicture.kinds[p.contentType] ?? "img"
            var name = "\(base.isEmpty ? "picture" : base).\(ext)", n = 2
            while names.contains(where: { $0.lowercased() == name.lowercased() }) { name = "\(base.isEmpty ? "picture" : base)-\(n).\(ext)"; n += 1 }
            names.append(name)
        }

        // 制御文字と、YAML が改行と見る文字(U+2028 など)は、1 行の項目に入れない
        func clean(_ s: String) -> String { String(String.UnicodeScalarView(s.unicodeScalars.map { $0.properties.generalCategory == .control || $0.properties.isWhitespace ? " " : $0 })) }
        func line(_ s: String) -> String { MarkdownFile.format(clean(s)) }
        var front = ["id: \(id)", "type: \(type)", "title: \(line(e.title))", "url: \(e.url.map(line) ?? "null")"]
        if let u = e.url { front.append("site: \(URLComponents(string: u)?.host.map { line($0.lowercased()) } ?? "null")") }
        front += ["collections: []", "tags: []", "status: inbox", "archived: null", "created: \(ItemStore.iso(created))", "updated: \(ItemStore.iso(now))"]
        // CLI に、元のページを取りに行かせない
        if type == "clip" { front += ["capture:", "  state: skipped", "  at: null", "  error: null"] }
        front.append("related: []")
        var parts = [plain(e.markdown.trimmingCharacters(in: .newlines), demoting: type == "clip")].filter { !$0.isEmpty }
        parts += names.map { "![](<\(stem)/\($0)>)" }
        let body = parts.isEmpty ? "" : (type == "clip" ? "## メモ\n\n" : "") + parts.joined(separator: "\n\n") + "\n"
        guard var f = MarkdownFile(parsing: "---\n" + front.joined(separator: "\n") + "\n---\n" + body) else { throw ItemStoreError.notAnItem(stem) }
        f.setList("tags", e.tags.map(clean))
        let text = f.render()

        try fm.createDirectory(at: file.deletingLastPathComponent(), withIntermediateDirectories: true)
        do {
            if !names.isEmpty {
                // 途中でアプリが落ちても、画像だけが置き場(iCloud)に残らないように、外でそろえてから移す
                let tmp = try fm.url(for: .itemReplacementDirectory, in: .userDomainMask, appropriateFor: folder, create: true)
                defer { try? fm.removeItem(at: tmp) }
                let made = tmp.appendingPathComponent(stem)
                try fm.createDirectory(at: made, withIntermediateDirectories: false)
                for (name, p) in zip(names, pictures) {
                    let u = made.appendingPathComponent(name)
                    try p.1.write(to: u)
                    guard try Data(contentsOf: u) == p.1 else { throw CocoaError(.fileWriteUnknown) }
                }
                try fm.moveItem(at: made, to: folder)
            }
            // 資料のファイルは最後(CLI が、画像のそろわない資料を見ないように)
            try put(Data(text.utf8), file)
            guard try String(contentsOf: file, encoding: .utf8) == text else { throw CocoaError(.fileWriteUnknown) }
        } catch {
            // いま作った名前(新しい ID)のものだけを片付ける
            try? fm.removeItem(at: file)
            try? fm.removeItem(at: folder)
            throw error
        }
        return "\(dir)/\(stem).md"
    }

    /// CLI は「## 本文」などの見出しの下を自分で書き直すので、人が書いた #・## は 2 つ下げる(CLI の doc.demote と同じ決まり)。
    /// 閉じていないコードの囲みは、うしろに足す画像まで飲み込まないように閉じる
    private static func plain(_ s: String, demoting: Bool) -> String {
        var fence: String?
        var out = s.components(separatedBy: "\n").map { l -> String in
            let t = l.drop { $0.isWhitespace }
            if let f = fence { if t.hasPrefix(f) { fence = nil }; return l }
            if let f = ["```", "~~~"].first(where: { t.hasPrefix($0) }) { fence = f; return l }
            let marks = t.prefix { $0 == "#" }.count, next = t.dropFirst(marks).first
            return demoting && (1...2).contains(marks) && (next == nil || next!.isWhitespace) ? "##" + t : l
        }
        if let fence { out.append(fence) }
        return out.joined(separator: "\n")
    }

    private static func put(_ d: Data, _ url: URL) throws {
        var thrown: Error?, coord: NSError?
        NSFileCoordinator(filePresenter: nil).coordinate(writingItemAt: url, options: [], error: &coord) { u in
            do { try d.write(to: u, options: .atomic) } catch { thrown = error }
        }
        if let e = thrown ?? coord { throw e }
    }
}
