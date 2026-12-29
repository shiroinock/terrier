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
/// 変更には「どの Mac の、何番目か」(`Dot`)と、そのとき見えていた番号(`clock`)を、暗号の中に書く。
/// 番号が抜けていれば、まだ届いていない変更があると分かる。束(`base`)は、含めた番号(`covers`)を持つ。
/// 束が含めたはずの版が束に無ければ、詰め直しで消したものとして扱う(あとから古いファイルが戻ってきても、生き返らない)。
public struct VaultStore: Sendable {
    public typealias Clock = [String: Int]

    public struct Dot: Codable, Hashable, Sendable {
        public let device: String
        public let n: Int
        static let imported = Dot(device: "import", n: 1)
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
    }

    /// 開いたときに見つかった、足りないもの・読めないもの。空でなければ、画面に出す
    public struct Problems: Equatable, Sendable {
        /// iCloud から、まだ落ちてきていないファイル
        public var waiting: [String] = []
        /// あるはずなのに見当たらない変更
        public var missing: [Dot] = []
        /// 読めない・書き換えられているファイル
        public var damagedFiles: [String] = []
        /// 暗号の合わない記録の ID
        public var damagedRecords: [String] = []
        /// 見当たらない・大きさの合わない画像の ID
        public var missingBlobs: [String] = []

        public var isEmpty: Bool { self == Problems() }
        /// 古い版を出しているかもしれない
        public var mayBeStale: Bool { !(waiting.isEmpty && missing.isEmpty && damagedFiles.isEmpty && damagedRecords.isEmpty) }
    }

    public struct Contents: Sendable {
        /// 消した印の付いた記録も入っている
        public var records: [String: Record] = [:]
        public var problems = Problems()
        /// 見えている番号。この Mac の中に控えておき、次に開くとき `remembered` に渡す
        public var clock: Clock = [:]
        fileprivate var blobs: [Blob] = []
        fileprivate var seen: Clock = [:]
        fileprivate var files: [URL] = []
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

    public struct Blob: Codable, Hashable, Sendable {
        public let id: String
        public let byteSize: Int
        enum CodingKeys: String, CodingKey { case id, byteSize = "byte_size" }
    }

    fileprivate struct Sealed: Codable, Sendable {
        var id, type: String
        var nonce, ciphertext: String?   // 消した印だけのとき無い
        var tombstone: Bool
        var dot: Dot
        var parents: [Dot]
        var at: String
    }

    private struct Change: Codable { var dot: Dot; var clock: Clock; var records: [Sealed]; var blobs: [Blob] }
    private struct Base: Codable { var covers: Clock; var clock: Clock; var records: [Sealed]; var blobs: [Blob] }

    /// nou から写したもの。写すときは鍵を使わないので、この束だけは、記録の種類と ID が外からも読める(nou の D1 と同じ)
    private struct Import: Codable {
        struct Row: Codable {
            let id, record_type, nonce, ciphertext, updated_at: String
            let crypto_version, schema_version, tombstone: Int
        }
        let format: String
        let vault_id: String
        let records: [Row]
        let blobs: [Blob]
    }

    public let dir: URL
    public let envelope: VaultEnvelope

    /// 置き場にある保管庫
    public static func all(root: URL) -> [VaultStore] {
        let base = root.appendingPathComponent("vault", isDirectory: true)
        return ((try? FileManager.default.contentsOfDirectory(atPath: base.path)) ?? []).sorted()
            .compactMap { try? VaultStore(dir: base.appendingPathComponent($0, isDirectory: true)) }
    }

    public init(dir: URL) throws {
        self.dir = dir
        do { envelope = try JSONDecoder().decode(VaultEnvelope.self, from: Data(contentsOf: dir.appendingPathComponent("key.json"))) } catch { throw VaultError.damaged("key.json") }
    }

    public func unlock(_ code: VaultRecoveryCode) throws -> VaultKey { try VaultKey(envelope: envelope, recovery: code) }

    // MARK: 開く

    /// - Parameter remembered: 前にこの Mac で見えていた番号。置き場が巻き戻っていたら気付ける
    public func open(_ key: VaultKey, remembered: Clock = [:]) -> Contents {
        guard key.vaultID == envelope.vaultID else { return Contents(problems: Problems(damagedFiles: ["key.json"])) }
        var out = Contents()
        var bases: [Base] = [], changes: [Change] = []
        for name in names("base") + names("changes") {
            guard let d = read(name, &out.problems) else { continue }
            do {
                let plain = try key.openFile(d, name: name)
                if name.hasPrefix("base/") { bases.append(try JSONDecoder().decode(Base.self, from: plain)) } else { changes.append(try JSONDecoder().decode(Change.self, from: plain)) }
                out.files.append(dir.appendingPathComponent(name))
            } catch { out.problems.damagedFiles.append(name) }
        }
        var covers: Clock = [:]
        for b in bases { covers.merge(b.covers, uniquingKeysWith: max) }
        // 番号の重なり(控えをなくした Mac など)は、どちらかを黙って捨てずに知らせる
        var byDot: [Dot: Change] = [:]
        for c in changes { if byDot.updateValue(c, forKey: c.dot) != nil { out.problems.damagedFiles.append("changes(番号の重なり)") } }

        var sealed = bases.flatMap(\.records) + changes.flatMap(\.records)
        var blobs = bases.flatMap(\.blobs) + changes.flatMap(\.blobs)
        var have = Set(changes.map(\.dot))
        if exists("import.vault") {
            if let d = read("import.vault", &out.problems) {
                if let i = try? JSONDecoder().decode(Import.self, from: d), i.format == "terrier-vault-import-1", i.vault_id == key.vaultID {
                    have.insert(.imported)
                    out.files.append(dir.appendingPathComponent("import.vault"))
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
        clock.merge([Dot.imported.device: 1], uniquingKeysWith: max)
        for c in bases.map(\.clock) + bases.map(\.covers) + changes.map(\.clock) + changes.map({ [$0.dot.device: $0.dot.n] }) { clock.merge(c, uniquingKeysWith: max) }
        for (d, n) in clock.sorted(by: { $0.key < $1.key }) where n > covers[d, default: 0] {
            for i in (covers[d, default: 0] + 1)...n where !have.contains(Dot(device: d, n: i)) { out.problems.missing.append(Dot(device: d, n: i)) }
        }
        out.clock = clock
        out.seen = covers
        for d in have { out.seen.merge([d.device: d.n], uniquingKeysWith: max) }

        // 束が含めたはずなのに、その束に無い版は、詰め直しで消したもの
        struct Mark: Hashable { let id: String, dot: Dot }
        let inBase = bases.map { b in (b.covers, Set(b.records.map { Mark(id: $0.id, dot: $0.dot) })) }
        var versions: [String: [Dot: Sealed]] = [:]
        for s in sealed where inBase.allSatisfy({ $0.0[s.dot.device, default: 0] < s.dot.n || $0.1.contains(Mark(id: s.id, dot: s.dot)) }) {
            versions[s.id, default: [:]][s.dot] = s
        }
        for (id, all) in versions {
            let replaced = Set(all.values.flatMap(\.parents))
            var heads: [Version] = []
            for s in all.values where !replaced.contains(s.dot) {
                var plain: Data?
                if let n = s.nonce, let c = s.ciphertext {
                    do { plain = try key.openRecord(id: s.id, type: s.type, nonce: n, ciphertext: c) } catch { out.problems.damagedRecords.append(id); continue }
                } else if !s.tombstone { out.problems.damagedRecords.append(id); continue }
                heads.append(Version(id: s.id, type: s.type, dot: s.dot, at: s.at, plaintext: s.tombstone ? nil : plain, sealed: s))
            }
            heads.sort { ($0.at, $0.dot.device, $0.dot.n) > ($1.at, $1.dot.device, $1.dot.n) }
            if let first = heads.first { out.records[id] = Record(current: first, others: Array(heads.dropFirst())) }
        }
        out.blobs = Array(Set(blobs))
        for b in out.blobs {
            let size = (try? FileManager.default.attributesOfItem(atPath: blobURL(b.id).path))?[.size] as? Int
            if !Self.isSafeName(b.id) || size != b.byteSize { out.problems.missingBlobs.append(b.id) }
        }
        out.problems.waiting.sort(); out.problems.damagedRecords.sort(); out.problems.missingBlobs.sort()
        return out
    }

    /// 画像の暗号文
    public func blob(_ id: String) throws -> Data {
        guard Self.isSafeName(id) else { throw VaultError.damaged("画像の名前") }
        return try Data(contentsOf: blobURL(id))
    }

    // MARK: 書く

    /// 1 回の変更を書く(まとめて渡した記録は、全部入るか、全部入らないか)。
    /// - Parameters:
    ///   - device: この Mac の印。置き場の外(この Mac の中)に控えた乱数
    ///   - contents: 開いたときの中身。書いたら、開き直す
    @discardableResult
    public func write(_ drafts: [Draft], blobs: [Blob] = [], device: String, at: Date = Date(), after contents: Contents, key: VaultKey) throws -> Dot {
        let dot = Dot(device: device, n: contents.clock[device, default: 0] + 1)
        let when = Self.stamp(at)
        let records = try drafts.map { d -> Sealed in
            let box = try d.plaintext.map { try key.sealRecord(id: d.id, type: d.type, plaintext: $0) }
            return Sealed(id: d.id, type: d.type, nonce: box?.nonce, ciphertext: box?.ciphertext, tombstone: d.plaintext == nil, dot: dot, parents: d.replaces, at: when)
        }
        try seal(Change(dot: dot, clock: contents.clock, records: records, blobs: blobs), in: "changes", key: key)
        return dot
    }

    /// 詰め直す:いまの版だけを新しい束に書き、前のファイルを消す。前の版と、消した記録の暗号文が、置き場から無くなる。
    /// 足りないものがあるときは、断る(まだ届いていない変更を、消したことにしてしまうため)。
    public func compact(_ contents: Contents, key: VaultKey) throws {
        guard contents.problems.isEmpty else { throw VaultError.incomplete }
        let live = contents.records.values.flatMap { [$0.current] + $0.others }.compactMap { v -> Sealed? in
            var s = v.sealed
            s.parents = []
            return s.tombstone ? nil : s
        }
        try seal(Base(covers: contents.seen, clock: contents.clock, records: live, blobs: contents.blobs), in: "base", key: key)
        for f in contents.files { try FileManager.default.removeItem(at: f) }
    }

    private func seal<T: Encodable>(_ value: T, in sub: String, key: VaultKey) throws {
        let name = "\(sub)/\(UUID().uuidString.lowercased()).vault"
        try Self.place(try key.sealFile(JSONEncoder().encode(value), name: name), at: dir.appendingPathComponent(name))
    }

    /// 書き終えてから、名前を付けて置く。あるものは上書きしない
    static func place(_ data: Data, at url: URL) throws {
        let fm = FileManager.default
        try fm.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        let tmp = try fm.url(for: .itemReplacementDirectory, in: .userDomainMask, appropriateFor: url, create: true)
        defer { try? fm.removeItem(at: tmp) }
        let part = tmp.appendingPathComponent(url.lastPathComponent)
        try data.write(to: part)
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

    /// まだ落ちてきていないファイルは、`.<名前>.icloud` という身代わりのことがある
    private func names(_ sub: String) -> [String] {
        let all = (try? FileManager.default.contentsOfDirectory(atPath: dir.appendingPathComponent(sub).path)) ?? []
        return Set(all.map(Self.realName)).filter { $0.hasSuffix(".vault") }.sorted().map { "\(sub)/\($0)" }
    }

    private static func realName(_ n: String) -> String { n.hasPrefix(".") && n.hasSuffix(".icloud") ? String(n.dropFirst().dropLast(7)) : n }

    private func exists(_ name: String) -> Bool {
        let u = dir.appendingPathComponent(name)
        return [u, placeholder(u)].contains { FileManager.default.fileExists(atPath: $0.path) }
    }

    private func placeholder(_ u: URL) -> URL { u.deletingLastPathComponent().appendingPathComponent(".\(u.lastPathComponent).icloud") }

    /// 落ちてきていなければ、取り寄せを頼んで `waiting` に数える(読もうとして、画面を待たせない)
    private func read(_ name: String, _ p: inout Problems) -> Data? {
        let u = dir.appendingPathComponent(name)
        let status = try? u.resourceValues(forKeys: [.ubiquitousItemDownloadingStatusKey]).ubiquitousItemDownloadingStatus
        if !FileManager.default.fileExists(atPath: u.path) || status == .notDownloaded {
            try? FileManager.default.startDownloadingUbiquitousItem(at: u)
            p.waiting.append(name)
            return nil
        }
        guard let d = try? Data(contentsOf: u) else { p.damagedFiles.append(name); return nil }
        return d
    }
}
