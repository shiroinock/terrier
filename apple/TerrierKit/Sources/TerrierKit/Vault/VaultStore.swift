import Foundation

/// 保管庫の置き場。暗号文だけを置き、開いた中身はメモリーにだけ持つ。
///
///     vault/<保管庫の ID>/key.json         鍵を包んだもの(nou の envelope)
///     vault/<保管庫の ID>/import.vault     nou から写した記録の暗号文。写したあとは変えない
///     vault/<保管庫の ID>/base/*.vault     詰め直した束
///     vault/<保管庫の ID>/changes/*.vault  足す・直す・消すを 1 回するたびに、1 つ
///     vault/<保管庫の ID>/blobs/<画像の ID>
///
/// 書いたファイルは上書きしない。だから、複数の Mac が同時に書いても iCloud の衝突コピーは起きず、
/// 同じ記録を 2 台が直したら、両方の版が残る(`Record.others`)。
///
/// 変更には「どの書き手の、何番目か」(`Dot`。書き手は、保管庫を開くたびに新しく作る印なので、番号を使い回すことが無い)と、そのとき見えていた番号(`clock`)を、暗号の中に書く。
/// 番号が抜けていれば、まだ届いていない変更があると分かる。束(`base`)は、含めた番号(`covers`)を持つ。
/// 束が含めたはずの版が束に無ければ、詰め直しで消したものとして扱う(あとから古いファイルが戻ってきても、生き返らない)。
public struct VaultStore: Sendable {
    public typealias Clock = [String: Int]

    public struct Dot: Codable, Hashable, Sendable {
        public let writer: String
        public let n: Int
        static let imported = Dot(writer: "import", n: 1)
        /// 写したままの束を、鍵付きの束に入れた印。束を消して、書き換えた写しに戻されても、前に見えていた番号から気付ける
        /// 番号は詰め直すたびに進める(どの束が新しいかを決めるため)
        static let sealed = "sealed"
    }

    /// 書き手。保管庫を開いたら 1 つ作り、閉じるまで使う。控えない(前の番号を忘れて使い回すと、
    /// 新しい変更が「詰め直しで消した版」に見えてしまうので、いつも新しい印にする)
    public final class Writer: @unchecked Sendable {
        let id = UUID().uuidString.lowercased()
        private let lock = NSLock()
        private var n = 0
        public init() {}

        /// 置けたときだけ、番号を進める(置けなかった番号が、いつまでも「届いていない変更」に見えないように)
        func next(_ place: (Dot) throws -> Void) rethrows -> Dot {
            lock.lock(); defer { lock.unlock() }
            let d = Dot(writer: id, n: n + 1)
            try place(d)
            n += 1
            return d
        }
    }

    /// 記録の 1 つの版
    public struct Version: Sendable {
        public let id, type: String
        public let dot: Dot
        public let at: String
        /// 消した印のとき nil
        public let plaintext: Data?
        fileprivate let sealed: Sealed
    }

    public struct Record: Sendable {
        /// いちばん新しい版
        public let current: Version
        /// 別の Mac が同時に直した版。人が選ぶまで残す
        public let others: [Version]
        /// いまある版の全部。直す・消す・選ぶときは、これを `Draft.replaces` に渡す(片方だけを直すなら、その版の `dot`)
        public let heads: [Dot]
    }

    /// 開いたときに見つかった、足りないもの・読めないもの。空でなければ、画面に出す
    public struct Problems: Equatable, Sendable {
        public init() {}
        /// iCloud から、まだ落ちてきていないファイル
        public var waiting: [String] = []
        /// あるはずなのに見当たらない変更
        public var missing: [Dot] = []
        /// あるのに、いま読めないファイル・フォルダ(権限・一時の不調)。失ったのではないので、詰め直しはいつも断る
        public var unreadable: [String] = []
        /// 壊れている・書き換えられているファイル
        public var damagedFiles: [String] = []
        /// 暗号の合わない記録の ID
        public var damagedRecords: [String] = []
        /// 見当たらない・大きさの合わない画像の ID
        public var missingBlobs: [String] = []
        /// 手元に無い(iCloud にある)画像の ID。見るときに取り寄せればよいので、困りごとには数えない
        public var waitingBlobs: [String] = []

        public var isEmpty: Bool { !mayBeStale && missingBlobs.isEmpty }
        /// 古い版を出しているかもしれない
        public var mayBeStale: Bool { !(waiting.isEmpty && missing.isEmpty && unreadable.isEmpty && damagedFiles.isEmpty && damagedRecords.isEmpty) }
    }

    public struct Imported: Equatable, Sendable {
        /// 記録の全部(消した印も入れる)・うち消した印・画像
        public let records, tombstones, pictures: Int
        /// 開けた記録(消した印も入れる)・手元か iCloud にあって、大きさの合う画像
        public var opened = 0, present = 0
    }

    public struct Contents: Sendable {
        /// 消した印の付いた記録も入っている
        public var records: [String: Record] = [:]
        public var problems = Problems()
        /// 見えている番号。この Mac の中に控えておき、次に開くとき `remembered` に渡す
        public var clock: Clock = [:]
        fileprivate var blobs: [BlobRef] = []
        /// nou から写したままの束を使っている。この束は鍵で守られていない(消した印や、行の有無を書き換えられても気付けない)ので、
        /// 人が中身と数を確かめたら、`compact` で鍵付きの束に置き換える
        public var needsSealing: Bool { imported != nil }
        /// 写したままの束の中の数。写すコマンドが出した数と、人が見比べる
        public var imported: Imported?
        /// もう要らないファイルがある(`sweep` で消す)
        public var hasLeftovers: Bool { !leftovers.isEmpty || !trash.isEmpty }
        fileprivate var leftovers: [URL] = []
        fileprivate var trash: Set<String> = []
        fileprivate var bases: [URL] = []
        fileprivate var keyFits = false
        /// ファイルや記録があるのに、この鍵では 1 つも開けられない(合わない鍵)
        public var isWrongKey: Bool { !keyFits && !(problems.damagedFiles.isEmpty && problems.damagedRecords.isEmpty) }
        fileprivate var dir: URL?
    }

    public struct Draft: Sendable {
        public let id, type: String
        public let plaintext: Data?
        public let replaces: [Dot]

        /// - Parameters:
        ///   - plaintext: 記録の中身。消すときは nil
        ///   - replaces: 直した元の版。2 つの版から選んだときは、両方
        public init(id: String, type: String, plaintext: Data?, replaces: [Dot]) {
            (self.id, self.type, self.plaintext, self.replaces) = (id, type, plaintext, replaces)
        }
    }

    /// 画像 1 枚。持ち主は、資料の ID から鍵で作った印で覚える(`VaultKey.ownerToken`)
    public struct Blob: Sendable {
        public let id: String
        public let byteSize: Int
        public let itemID: String
        public init(id: String, byteSize: Int, itemID: String) { (self.id, self.byteSize, self.itemID) = (id, byteSize, itemID) }
    }

    fileprivate struct BlobRef: Codable, Hashable, Sendable {
        let id: String
        let byteSize: Int
        let owner: String
        enum CodingKeys: String, CodingKey { case id, byteSize = "byte_size", owner = "owner_token" }
    }

    fileprivate struct Mark: Codable, Hashable, Sendable { let id: String, dot: Dot }

    fileprivate struct Sealed: Codable, Sendable {
        var id, type: String
        var nonce, ciphertext: String?   // 消した印だけのとき無い
        var tombstone: Bool
        var dot: Dot
        var parents: [Dot]
        var at: String
    }

    private struct Change: Codable { var dot: Dot; var clock: Clock; var records: [Sealed]; var blobs: [BlobRef] }
    /// 詰め直した束。消した記録は、中身の無い印だけを残す(まだ届いていない別の Mac の直しと、どちらにするかを人に聞けるように)。
    /// `trash` は、詰め直したときに誰も指していなかった画像
    private struct Base: Codable { var covers, clock: Clock; var records: [Sealed]; var blobs: [BlobRef]; var trash: [String] }

    /// nou から写したもの。写すときは鍵を使わないので、この束だけは、記録の種類と ID が外からも読める(nou の D1 と同じ)
    private struct Import: Codable {
        struct Row: Codable {
            let id, record_type, nonce, ciphertext, updated_at: String
            let crypto_version, schema_version, tombstone: Int
        }
        let format: String
        let vault_id: String
        let records: [Row]
        let blobs: [BlobRef]
    }

    public let dir: URL
    public let envelope: VaultEnvelope
    /// iCloud に上がっているか(試験で差し替える)
    var isUploaded: @Sendable (URL) -> Bool = VaultStore.uploaded

    /// 置き場にある保管庫
    public enum Found: Sendable {
        case ready(VaultStore)
        /// `key.json` が、iCloud からまだ落ちてきていない(取り寄せを頼んだ)
        case waiting(id: String)
        case damaged(id: String)
        /// フォルダが、いま開けない
        case unreadable(id: String)
    }

    public static func all(root: URL) throws -> [Found] {
        let base = root.appendingPathComponent("vault", isDirectory: true)
        return try list(base).filter { !$0.hasPrefix(".") }.sorted().compactMap { id in
            let dir = base.appendingPathComponent(id, isDirectory: true)
            guard (try? list(dir)) != nil else { return FileManager.default.isFolder(dir) ? .unreadable(id: id) : nil }
            switch state(dir.appendingPathComponent("key.json")) {
            case .absent: return nil   // 写している途中(key.json は最後に置く)
            case .waiting: return .waiting(id: id)
            case .here: return (try? VaultStore(dir: dir)).map { .ready($0) } ?? .damaged(id: id)
            }
        }
    }

    public init(dir: URL) throws {
        self.dir = dir
        do { envelope = try JSONDecoder().decode(VaultEnvelope.self, from: Data(contentsOf: dir.appendingPathComponent("key.json"))) } catch { throw VaultError.damaged("key.json") }
    }

    public func unlock(_ code: VaultRecoveryCode) throws -> VaultKey { try VaultKey(envelope: envelope, recovery: code) }

    // MARK: 開く

    /// - Parameter remembered: 前にこの Mac で見えていた番号。置き場が巻き戻っていたら気付ける
    public func open(_ key: VaultKey, remembered: Clock = [:]) -> Contents {
        guard key.vaultID == envelope.vaultID else { var c = Contents(); c.problems.damagedFiles = ["key.json"]; return c }
        var out = Contents()
        out.dir = dir
        var bases: [Base] = [], changes: [Change] = [], baseNames: [String] = [], changeNames: [String] = []
        for name in names("base", &out.problems) + names("changes", &out.problems) {
            guard let d = read(name, &out.problems) else { continue }
            do {
                let plain = try key.openFile(d, name: name)
                if name.hasPrefix("base/") { bases.append(try JSONDecoder().decode(Base.self, from: plain)); baseNames.append(name) } else { changes.append(try JSONDecoder().decode(Change.self, from: plain)); changeNames.append(name) }
                out.keyFits = true
            } catch { out.problems.damagedFiles.append(name) }
        }
        var covers: Clock = [:]
        for b in bases { covers.merge(b.covers, uniquingKeysWith: max) }
        // 番号は重ならないはず。重なっていたら、どちらかを黙って捨てずに知らせる
        var byDot: [Dot: Change] = [:]
        for c in changes { if byDot.updateValue(c, forKey: c.dot) != nil { out.problems.damagedFiles.append("changes(番号の重なり)") } }

        var sealed = bases.flatMap(\.records) + changes.flatMap(\.records)
        var blobs = bases.flatMap(\.blobs) + changes.flatMap(\.blobs)
        // 要らなくなったファイル:束に入った変更と、ほかの束に丸ごと含まれる束
        func holds(_ a: Base, _ b: Base) -> Bool { b.covers.allSatisfy { a.covers[$0.key, default: 0] >= $0.value } }
        for (i, b) in bases.enumerated() {
            let old = bases.indices.contains { $0 != i && holds(bases[$0], b) && (!holds(b, bases[$0]) || baseNames[$0] > baseNames[i]) }
            if old { out.leftovers.append(dir.appendingPathComponent(baseNames[i])) } else { out.bases.append(dir.appendingPathComponent(baseNames[i])); out.trash.formUnion(b.trash) }
        }
        out.leftovers += zip(changes, changeNames).filter { c, _ in bases.contains { $0.covers[c.dot.writer, default: 0] >= c.dot.n } }.map { dir.appendingPathComponent($0.1) }
        var have = Set(changes.map(\.dot))
        if covers[Dot.imported.writer, default: 0] >= 1 {
            // もう鍵付きの束に入れた。鍵で守られていないこのファイルが戻ってきても、見ない
            let u = dir.appendingPathComponent("import.vault")
            out.leftovers += [u, Self.placeholder(u)].filter { FileManager.default.fileExists(atPath: $0.path) }
        } else if Self.state(dir.appendingPathComponent("import.vault")) != .absent {
            if let d = read("import.vault", &out.problems) {
                if let i = try? JSONDecoder().decode(Import.self, from: d), i.format == "terrier-vault-import-1", i.vault_id == key.vaultID {
                    have.insert(.imported)
                    out.imported = Imported(records: i.records.count, tombstones: i.records.filter { $0.tombstone != 0 }.count, pictures: i.blobs.count)
                    blobs += i.blobs
                    for r in i.records {
                        if r.crypto_version != 1 || r.schema_version != 1 { out.problems.damagedRecords.append(r.id); continue }
                        sealed.append(Sealed(id: r.id, type: r.record_type, nonce: r.nonce, ciphertext: r.ciphertext, tombstone: r.tombstone != 0,
                                             dot: .imported, parents: [], at: r.updated_at))
                    }
                } else { out.problems.damagedFiles.append("import.vault") }
            }
        }

        // 番号の抜け
        var clock = remembered
        clock.merge([Dot.imported.writer: 1], uniquingKeysWith: max)
        for c in bases.map(\.clock) + bases.map(\.covers) + changes.map(\.clock) + changes.map({ [$0.dot.writer: $0.dot.n] }) { clock.merge(c, uniquingKeysWith: max) }
        for (d, n) in clock.sorted(by: { $0.key < $1.key }) where n > covers[d, default: 0] {
            for i in (covers[d, default: 0] + 1)...n where !have.contains(Dot(writer: d, n: i)) { out.problems.missing.append(Dot(writer: d, n: i)) }
        }
        out.clock = clock

        // 束が含めたはずなのに、その束に無い版は、詰め直しで消したもの
        let inBase = bases.map { b in (b.covers, Set(b.records.map { Mark(id: $0.id, dot: $0.dot) })) }
        var versions: [String: [Dot: Sealed]] = [:]
        for s in sealed where inBase.allSatisfy({ $0.0[s.dot.writer, default: 0] < s.dot.n || $0.1.contains(Mark(id: s.id, dot: s.dot)) }) {
            versions[s.id, default: [:]][s.dot] = s
        }
        for (id, all) in versions {
            let replaced = Set(all.values.flatMap(\.parents))
            var heads: [Version] = []
            for s in all.values where !replaced.contains(s.dot) {
                var plain: Data?
                if let n = s.nonce, let c = s.ciphertext {
                    do { plain = try key.openRecord(id: s.id, type: s.type, nonce: n, ciphertext: c); out.keyFits = true } catch { out.problems.damagedRecords.append(id); continue }
                } else if !s.tombstone { out.problems.damagedRecords.append(id); continue }
                heads.append(Version(id: s.id, type: s.type, dot: s.dot, at: s.at, plaintext: s.tombstone ? nil : plain, sealed: s))
            }
            heads.sort { ($0.at, $0.dot.writer, $0.dot.n) > ($1.at, $1.dot.writer, $1.dot.n) }
            // どの版も消した印なら、決めることは無い
            if let first = heads.first { out.records[id] = Record(current: first, others: heads.contains { $0.plaintext != nil } ? Array(heads.dropFirst()) : [], heads: heads.map(\.dot)) }
        }
        out.blobs = Array(Set(blobs))
        if let i = out.imported {
            out.imported?.opened = i.records - Set(out.problems.damagedRecords).count
            out.imported?.present = Set(out.blobs).filter { b in
                guard Self.isSafeName(b.id) else { return false }
                switch Self.state(blobURL(b.id), fetch: false) {
                case .absent: return false
                case .waiting: return true
                case .here: return (try? FileManager.default.attributesOfItem(atPath: blobURL(b.id).path))?[.size] as? Int == b.byteSize
                }
            }.count
        }
        for (id, size) in inUse(out, key) {
            let b = (id: id, byteSize: size)
            guard Self.isSafeName(b.id) else { out.problems.missingBlobs.append(b.id); continue }
            let u = blobURL(b.id)
            // ここでは取り寄せない(開くたびに、全部の画像を落とすことになる)
            switch Self.state(u, fetch: false) {
            case .waiting: out.problems.waitingBlobs.append(b.id)
            case .absent: out.problems.missingBlobs.append(b.id)
            case .here:
                if (try? FileManager.default.attributesOfItem(atPath: u.path))?[.size] as? Int != b.byteSize { out.problems.missingBlobs.append(b.id) }
            }
        }
        let used = inUse(out, key)
        out.trash = out.trash.filter { b in used[b] == nil && Self.isSafeName(b) && [blobURL(b), Self.placeholder(blobURL(b))].contains { FileManager.default.fileExists(atPath: $0.path) } }
        out.problems.waitingBlobs.sort()
        out.problems.waiting.sort(); out.problems.damagedRecords.sort(); out.problems.missingBlobs.sort()
        return out
    }

    /// 画像の暗号文。まだ落ちてきていなければ、落ちるまで待つことがあるので、画面の外で呼ぶ
    public func blob(_ id: String) throws -> Data {
        guard Self.isSafeName(id) else { throw VaultError.damaged("画像の名前") }
        var error: NSError?, out: Result<Data, Error> = .failure(VaultError.damaged("画像"))
        NSFileCoordinator().coordinate(readingItemAt: blobURL(id), error: &error) { u in out = Result { try Data(contentsOf: u) } }
        if let error { throw error }
        return try out.get()
    }

    /// 画像の暗号文が、手元にも iCloud にも無い
    func lacksBlob(_ id: String) -> Bool { !Self.isSafeName(id) || Self.state(blobURL(id), fetch: false) == .absent }

    /// 画像の暗号文が手元にあるか。落ちてきていなければ、取り寄せを頼む
    public func hasBlob(_ id: String) -> Bool { Self.isSafeName(id) && Self.state(blobURL(id)) == .here }

    /// 使っている画像(ID → 大きさ)。持ち主の資料の、いまある版のどれかが指しているもの。
    /// 知らない持ち主の画像は、記録がまだ届いていないだけかもしれないので、使っていることにする
    private func inUse(_ c: Contents, _ key: VaultKey) -> [String: Int] {
        guard !c.blobs.isEmpty else { return [:] }
        let owners = Dictionary(c.records.map { (key.ownerToken(itemID: $0.key), $0.value) }, uniquingKeysWith: { a, _ in a })
        return c.blobs.reduce(into: [:]) { out, b in
            let used = owners[b.owner].map { r in ([r.current] + r.others).contains { $0.plaintext.map { Self.points($0, at: b.id) } ?? false } } ?? true
            if used { out[b.id] = b.byteSize }
        }
    }

    /// 画像の ID は長い乱数なので、中身の形によらず、文字があるかだけを見る
    private static func points(_ plaintext: Data, at blob: String) -> Bool { plaintext.range(of: Data(blob.utf8)) != nil }

    // MARK: 書く

    /// 1 回の変更を書く(まとめて渡した記録は、全部入るか、全部入らないか)。書いたら、開き直す。
    /// - Parameters:
    ///   - blobs: 足した画像。先に `writeBlob` で置き、それを指す資料と同じ変更で書く。
    ///     資料の中身から外すと、暗号文は次の詰め直しで消える
    @discardableResult
    public func write(_ drafts: [Draft], blobs: [Blob] = [], by writer: Writer, at: Date = Date(), after contents: Contents, key: VaultKey) throws -> Dot {
        try check(contents, key)
        guard Set(drafts.map(\.id)).count == drafts.count else { throw VaultError.duplicateID }
        guard blobs.allSatisfy({ b in drafts.contains { $0.id == b.itemID && $0.plaintext.map { Self.points($0, at: b.id) } ?? false } }) else { throw VaultError.strayPicture }
        // この鍵で 1 つも開けられないなら、合わない鍵。書くと、正しい鍵で読めないファイルが残る
        guard !contents.isWrongKey else { throw VaultError.wrongRecoveryKey }
        // まだ何も開けていなくて、読めていないファイルがあるなら、鍵が合うかも分からない
        guard contents.keyFits || contents.problems.waiting.isEmpty && contents.problems.unreadable.isEmpty else { throw VaultError.incomplete }
        let when = Self.stamp(at)
        let refs = blobs.map { BlobRef(id: $0.id, byteSize: $0.byteSize, owner: key.ownerToken(itemID: $0.itemID)) }
        return try writer.next { dot in
            let records = try drafts.map { d -> Sealed in
                let box = try d.plaintext.map { try key.sealRecord(id: d.id, type: d.type, plaintext: $0) }
                return Sealed(id: d.id, type: d.type, nonce: box?.nonce, ciphertext: box?.ciphertext, tombstone: d.plaintext == nil, dot: dot, parents: d.replaces, at: when)
            }
            _ = try seal(Change(dot: dot, clock: contents.clock, records: records, blobs: refs), in: "changes", key: key)
        }
    }

    /// 詰め直す:いまの版だけを新しい束に書き、前のファイルを消す。前の版と、消した記録・画像の暗号文が、置き場から無くなる。
    ///
    /// 足りないもの・読めないものが 1 つでもあるときは、断る(まだ届いていない変更を消したことにしたり、
    /// 合わない鍵で全部を壊れていると見て消したりしないため)。
    public func compact(_ contents: Contents, key: VaultKey) throws {
        try check(contents, key)
        guard !contents.problems.mayBeStale else { throw VaultError.incomplete }
        let kept = contents.records.values.flatMap { [$0.current] + $0.others }.map { v -> Sealed in
            var s = v.sealed
            s.parents = []
            if s.tombstone { (s.nonce, s.ciphertext) = (nil, nil) }
            return s
        }
        // 取り込みの確定では、生きている資料の画像は、指していないように見えても消さない(写したものの形を取り違えて、失わないため)
        let living = contents.needsSealing ? Set(contents.records.filter { $0.value.current.plaintext != nil || !$0.value.others.isEmpty }.map { key.ownerToken(itemID: $0.key) }) : []
        let used = inUse(contents, key)
        var covers = contents.clock
        covers[Dot.sealed, default: 0] += 1
        let base = Base(covers: covers, clock: covers, records: kept, blobs: contents.blobs, trash: contents.blobs.filter { used[$0.id] == nil && !living.contains($0.owner) }.map(\.id))
        let name = try seal(base, in: "base", key: key)
        // 前のファイルを消す前に、書いた束が読めることを確かめる
        let back = try JSONDecoder().decode(Base.self, from: key.openFile(Data(contentsOf: dir.appendingPathComponent(name)), name: name))
        guard back.records.count == kept.count, back.blobs.count == base.blobs.count, back.covers == base.covers else { throw VaultError.damaged(name) }

        do { try sweep(open(key, remembered: covers), key: key) } catch { throw VaultError.leftovers }
    }

    /// 詰め直して要らなくなったファイルを消す。新しい束が iCloud に上がるまでは、何も消さずに戻る
    /// (上がる前に消すと、ほかの Mac から中身が無くなり、この Mac が壊れたら戻せない)。開くたびに呼んでよい。
    public func sweep(_ contents: Contents, key: VaultKey) throws {
        try check(contents, key)
        guard contents.hasLeftovers, !contents.problems.mayBeStale, contents.bases.allSatisfy(isUploaded) else { return }
        // 開いたあとに書かれた変更が、画像をまた使っているかもしれない。消す直前に開き直して決める
        let now = open(key, remembered: contents.clock)
        guard !now.problems.mayBeStale, now.bases.allSatisfy(isUploaded) else { return }
        // iCloud から落ちてきていない身代わりも消す
        let dead = now.trash.map(blobURL)
        var failed: Error?
        for f in now.leftovers + dead + dead.map(Self.placeholder) {
            do { try FileManager.default.removeItem(at: f) } catch CocoaError.fileNoSuchFile {
                // もう無い(別の Mac も片付けた)
            } catch { failed = error }
        }
        if let failed { throw failed }
    }

    private static func uploaded(_ u: URL) -> Bool {
        // 置いたばかりのファイルは、まだ iCloud のものと見なされていないことがある。保管庫のほかのファイルでも見る
        let vault = u.deletingLastPathComponent().deletingLastPathComponent()
        guard [u, vault, vault.appendingPathComponent("key.json")].contains(where: { FileManager.default.isUbiquitousItem(at: $0) }) else { return true }
        return (try? u.resourceValues(forKeys: [.ubiquitousItemIsUploadedKey]))?.ubiquitousItemIsUploaded == true
    }

    /// 画像の暗号文を置く。`write` の `blobs` に入れるまでは、どの資料のものでもない
    public func writeBlob(_ ciphertext: Data, id: String) throws {
        guard Self.isSafeName(id) else { throw VaultError.damaged("画像の名前") }
        try Self.place(ciphertext, at: blobURL(id))
    }

    /// 資料の変更を書けなかったとき、先に置いた画像を片付ける(いま作った ID にだけ使う)
    func discardUnusedBlob(_ id: String) { if Self.isSafeName(id) { try? FileManager.default.removeItem(at: blobURL(id)) } }

    /// 別の保管庫の中身や鍵で、書いたり消したりしない
    private func check(_ c: Contents, _ key: VaultKey) throws {
        guard c.dir == dir, key.vaultID == envelope.vaultID else { throw VaultError.wrongVault }
    }

    private func seal<T: Encodable>(_ value: T, in sub: String, key: VaultKey) throws -> String {
        let name = "\(sub)/\(UUID().uuidString.lowercased()).vault"
        try Self.place(try key.sealFile(JSONEncoder().encode(value), name: name), at: dir.appendingPathComponent(name))
        return name
    }

    /// 書き終えてから、名前を付けて置く。あるものは上書きしない
    static func place(_ data: Data, at url: URL) throws {
        let fm = FileManager.default
        try fm.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        let tmp = try fm.url(for: .itemReplacementDirectory, in: .userDomainMask, appropriateFor: url, create: true)
        defer { try? fm.removeItem(at: tmp) }
        let part = tmp.appendingPathComponent(url.lastPathComponent)
        try data.write(to: part)
        // 電源が落ちても、名前だけがあって中身の無いファイルにならないように、ディスクまで書く
        let h = try FileHandle(forWritingTo: part)
        if fcntl(h.fileDescriptor, F_FULLFSYNC) != 0 { try h.synchronize() }
        try h.close()
        try fm.moveItem(at: part, to: url)
    }

    /// 版どうしを文字のまま比べるので、いつも UTC のミリ秒まで
    static func stamp(_ d: Date) -> String {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f.string(from: d)
    }

    // MARK: ファイル

    static func isSafeName(_ s: String) -> Bool {
        !s.isEmpty && s.utf8.count <= 200 && !s.hasPrefix(".") && s.utf8.allSatisfy { (48...57).contains($0) || (65...90).contains($0) || (97...122).contains($0) || $0 == 45 || $0 == 95 || $0 == 46 }
    }

    private func blobURL(_ id: String) -> URL { dir.appendingPathComponent("blobs").appendingPathComponent(id) }

    /// 無いフォルダは空。開けないフォルダを、空と取り違えない
    private static func list(_ dir: URL) throws -> [String] {
        do { return try FileManager.default.contentsOfDirectory(atPath: dir.path) } catch CocoaError.fileReadNoSuchFile { return [] } catch CocoaError.fileNoSuchFile { return [] }
    }

    private func names(_ sub: String, _ p: inout Problems) -> [String] {
        do {
            return Set(try Self.list(dir.appendingPathComponent(sub)).map(Self.realName)).filter { $0.hasSuffix(".vault") }.sorted().map { "\(sub)/\($0)" }
        } catch { p.unreadable.append(sub); return [] }
    }

    private static func realName(_ n: String) -> String { n.hasPrefix(".") && n.hasSuffix(".icloud") ? String(n.dropFirst().dropLast(7)) : n }

    private static func placeholder(_ u: URL) -> URL { u.deletingLastPathComponent().appendingPathComponent(".\(u.lastPathComponent).icloud") }

    private enum State { case here, waiting, absent }

    /// まだ落ちてきていないファイルは、`.<名前>.icloud` という身代わりか、中身の無いファイルになっている。取り寄せを頼む
    private static func state(_ u: URL, fetch: Bool = true) -> State {
        let fm = FileManager.default
        if fm.fileExists(atPath: u.path) {
            guard (try? u.resourceValues(forKeys: [.ubiquitousItemDownloadingStatusKey]))?.ubiquitousItemDownloadingStatus == .notDownloaded else { return .here }
        } else if !fm.fileExists(atPath: placeholder(u).path) { return .absent }
        if fetch { try? fm.startDownloadingUbiquitousItem(at: u) }
        return .waiting
    }

    /// 落ちてきていなければ `waiting` に数える(読もうとして、画面を待たせない)
    private func read(_ name: String, _ p: inout Problems) -> Data? {
        let u = dir.appendingPathComponent(name)
        guard Self.state(u) == .here else { p.waiting.append(name); return nil }
        guard let d = try? Data(contentsOf: u) else { p.unreadable.append(name); return nil }
        return d
    }
}

private extension FileManager {
    func isFolder(_ u: URL) -> Bool { var d: ObjCBool = false; return fileExists(atPath: u.path, isDirectory: &d) && d.boolValue }
}
