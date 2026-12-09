import Foundation

/// 保存で混ぜられなかった相手の版(`conflicts/` に置かれたファイル)。
public struct ConflictCopy: Identifiable, Hashable, Sendable {
    public var id: String { path }
    /// 置き場からの相対パス(`conflicts/…md`)
    public var path: String
    /// frontmatter の `id`(読めなければ nil)
    public var itemID: String?
    public var title: String
    public var modified: Date?
}

public enum ConflictError: Error, Equatable, CustomStringConvertible {
    case notAnItem(String)
    case sameFile
    case outsideRoot
    case differentID
    case missing(String)
    case partial(String)

    public var description: String {
        switch self {
        case .notAnItem(let p): return "frontmatter が読めない: \(p)"
        case .sameFile: return "同じファイルを 2 つ選んでいる"
        case .outsideRoot: return "置き場の外のファイルは扱わない"
        case .differentID: return "id が違うファイルは片付けない(画面の内容が古いかもしれない。開き直す)"
        case .missing(let p): return "ファイルが見つからない(画面の内容が古いかもしれない): \(p)"
        case .partial(let m): return m
        }
    }
}

/// 衝突の片付け(設計 §5.2・§5.3)。消さずに、使わない版は `conflicts/resolved/` に退避する
/// (画面の一覧には出ない。`conflicts/` の直下だけが「混ぜられなかった版」)。
/// 完全に捨てるのは「コピーを捨てる」だけで、ごみ箱へ移す。
public enum ConflictStore {
    /// `conflicts/` の下の Markdown。新しいものが先。
    public static func copies(root: URL) -> [ConflictCopy] {
        let dir = root.appendingPathComponent("conflicts")
        guard let names = try? FileManager.default.contentsOfDirectory(atPath: dir.path) else { return [] }
        var out: [ConflictCopy] = []
        for n in names.sorted() where n.hasSuffix(".md") && !n.hasPrefix(".") {
            let rel = "conflicts/" + n
            let url = dir.appendingPathComponent(n)
            let text = try? String(contentsOf: url, encoding: .utf8)
            let f = text.flatMap { MarkdownFile(parsing: $0) }
            let mod = (try? FileManager.default.attributesOfItem(atPath: url.path))?[.modificationDate] as? Date
            out.append(ConflictCopy(path: rel, itemID: f?.scalar("id"), title: f?.scalar("title") ?? n, modified: mod))
        }
        return out.sorted { ($0.modified ?? .distantPast) > ($1.modified ?? .distantPast) }
    }

    /// 手元の版(本体)を残し、相手の版のコピーをごみ箱へ移す。
    public static func discardCopy(root: URL, copy: String) throws {
        let url = try inConflicts(root: root, path: copy)
        try coordinatedWrite(url, options: .forDeleting) { u in
            var out: NSURL?
            try FileManager.default.trashItem(at: u, resultingItemURL: &out)
        }
    }

    /// 相手の版で本体を置き換え、コピーをごみ箱へ移す。手元の版は `conflicts/resolved/` に退避する。
    /// `updated` は今に進める(ほかの端末と取り込みが「新しい」と見るように)。
    public static func adoptCopy(root: URL, main: String, copy: String, now: Date = Date(), device: String = ItemStore.deviceName) throws {
        let copyURL = try inConflicts(root: root, path: copy)
        let mainURL = try ItemStore.resolve(root: root, path: main)
        guard FileManager.default.fileExists(atPath: mainURL.path) else { throw ConflictError.missing(main) }
        let copyText = try String(contentsOf: copyURL, encoding: .utf8)
        guard var f = MarkdownFile(parsing: copyText) else { throw ConflictError.notAnItem(copy) }
        f.setScalar("updated", ItemStore.iso(now), timestamp: true)
        let out = f.render()
        let copyID = f.scalar("id")
        // 本体の読み直し・退避・上書きを、調整した書き込みの中で続けて行う(読んだあとに届いた更新を、上書きで失わないため)
        try coordinatedWrite(mainURL) { u in
            let mineText = try String(contentsOf: u, encoding: .utf8)
            guard let mineFile = MarkdownFile(parsing: mineText) else { throw ConflictError.notAnItem(main) }
            guard let copyID, mineFile.scalar("id") == copyID else { throw ConflictError.differentID }
            let rel = try aside(root: root, id: mineFile.scalar("id") ?? "item", suffix: "mine", now: now, device: device)
            try mineText.write(to: try ItemStore.resolve(root: root, path: rel), atomically: true, encoding: .utf8)
            try out.write(to: u, atomically: true, encoding: .utf8)
        }
        do { try discardCopy(root: root, copy: copy) }
        catch { throw ConflictError.partial("本体は相手の版に置き換えた。コピーを片付けられなかった: \(error)") }
    }

    /// 同じ `id` のファイルが 2 つあるとき、`keep` を残し、`drop` は `conflicts/` に退避する。
    /// `mergeMeta` なら、`drop` のタグとコレクションを `keep` に足す(和集合)。本文などはそのまま `keep` のもの。
    /// - Returns: 退避した先(置き場からの相対パス)
    @discardableResult
    public static func resolveDuplicate(root: URL, keep: String, drop: String, mergeMeta: Bool,
                                        now: Date = Date(), device: String = ItemStore.deviceName) throws -> String {
        let keepURL = try ItemStore.resolve(root: root, path: keep)
        let dropURL = try ItemStore.resolve(root: root, path: drop)
        guard keepURL != dropURL else { throw ConflictError.sameFile }
        for (u, p) in [(keepURL, keep), (dropURL, drop)] where !FileManager.default.fileExists(atPath: u.path) { throw ConflictError.missing(p) }
        let dropText = try String(contentsOf: dropURL, encoding: .utf8)
        guard let dropFile = MarkdownFile(parsing: dropText) else { throw ConflictError.notAnItem(drop) }
        // 同じ id のものだけを片付ける(画面の内容が古くて、別のファイルを指していないか)
        guard let keepFile = MarkdownFile(parsing: try String(contentsOf: keepURL, encoding: .utf8)),
              keepFile.scalar("id") == dropFile.scalar("id") else { throw ConflictError.differentID }

        // 先にタグとコレクションを足す(足せなければ何も動かさない。足したあとで移せなくても、足し合わせはやり直しても同じ)
        if mergeMeta {
            let base = try ItemStore.load(root: root, path: keep)
            var mine = base
            let extra = EditableItem(dropFile)
            func union(_ a: [String], _ b: [String]) -> [String] {
                var seen = Set(a)
                return a + b.filter { seen.insert($0).inserted }
            }
            mine.tags = union(base.tags, extra.tags)
            mine.collections = union(base.collections, extra.collections)
            let outcome = try ItemStore.save(root: root, path: keep, base: base, mine: mine, now: now, device: device)
            // 足し合わせが混ざらなかったときは、使わない版を動かさない(タグが足されないまま、片付いたことにしない)
            if case .savedWithConflict = outcome { throw ConflictError.partial("タグとコレクションを足せなかった(残す版が同期で変わっていた)。開き直してやり直す") }
        }
        // 使わない版は消さずに退避する
        let rel = try aside(root: root, id: dropFile.scalar("id") ?? "item", suffix: "dup", now: now, device: device)
        let dest = try ItemStore.resolve(root: root, path: rel)
        try coordinatedMove(from: dropURL, to: dest)
        return rel
    }

    // MARK: 内部

    private static func inConflicts(root: URL, path: String) throws -> URL {
        let url = try ItemStore.resolve(root: root, path: path)
        // `conflicts/../items/…` のように抜けるものを断るため、整えたあとのパスで見る
        guard url.path.hasPrefix(root.standardizedFileURL.appendingPathComponent("conflicts").path + "/") else { throw ConflictError.outsideRoot }
        return url
    }

    /// 退避先(`conflicts/resolved/<id>-<時刻>-<端末>-<suffix>[-n].md`)の相対パス。使われていない名前を返し、フォルダを作る。
    private static func aside(root: URL, id: String, suffix: String, now: Date, device: String) throws -> String {
        let stem = "conflicts/resolved/\(safe(id, limit: 32))-\(stamp(now))-\(safe(device, limit: 24))-\(suffix)"
        var rel = stem + ".md"
        var n = 2
        while FileManager.default.fileExists(atPath: root.appendingPathComponent(rel).path) { rel = "\(stem)-\(n).md"; n += 1 }
        let dest = try ItemStore.resolve(root: root, path: rel)
        try FileManager.default.createDirectory(at: dest.deletingLastPathComponent(), withIntermediateDirectories: true)
        return rel
    }

    private static func coordinatedWrite(_ url: URL, options: NSFileCoordinator.WritingOptions = .forMerging,
                                         _ body: (URL) throws -> Void) throws {
        var thrown: Error?
        var coordError: NSError?
        NSFileCoordinator(filePresenter: nil).coordinate(writingItemAt: url, options: options, error: &coordError) { u in
            do { try body(u) } catch { thrown = error }
        }
        if let coordError { throw coordError }
        if let thrown { throw thrown }
    }

    /// 移す。元は `.forMoving`、先は `.forReplacing` で調整する(同期が途中の状態を見ないように)。
    private static func coordinatedMove(from src: URL, to dest: URL) throws {
        var thrown: Error?
        var coordError: NSError?
        NSFileCoordinator(filePresenter: nil).coordinate(writingItemAt: src, options: .forMoving, writingItemAt: dest, options: .forReplacing,
                                                        error: &coordError) { s, d in
            do { try FileManager.default.moveItem(at: s, to: d) } catch { thrown = error }
        }
        if let coordError { throw coordError }
        if let thrown { throw thrown }
    }

    static func stamp(_ d: Date) -> String {
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.timeZone = TimeZone(identifier: "UTC")
        f.dateFormat = "yyyyMMdd'T'HHmmss'Z'"
        return f.string(from: d)
    }

    /// ファイル名に入れる形。文字数で切る(日本語の端末名などでも、名前が 255 バイトを超えないように、既定は短めにする)
    static func safe(_ s: String, limit: Int = 32) -> String {
        let t = s.unicodeScalars.map { CharacterSet.alphanumerics.contains($0) || $0 == "-" ? Character($0) : "-" }
        let r = String(String(t).trimmingCharacters(in: CharacterSet(charactersIn: "-")).prefix(limit))
        return r.isEmpty ? "x" : r
    }
}
