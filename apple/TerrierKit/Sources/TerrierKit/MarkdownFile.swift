import Foundation

/// 資料の Markdown ファイル(frontmatter と本文)。
///
/// frontmatter は YAML として解かない。直したい項目の行だけを置き換えるので、知らない項目・並び・コメントはそのまま残る
/// (「知らない項目は、どの書き手も消さずに残す」)。扱えるのは最上位の項目と、1 段下の項目(`watch.state` など)だけ。
public struct MarkdownFile: Equatable, Sendable {
    public private(set) var front: [String]
    public var body: String
    private var eol: String
    private var endsAtMarker: Bool

    public init?(parsing text: String) {
        let eol = text.contains("\r\n") ? "\r\n" : "\n"
        var t = text
        if t.hasPrefix("\u{feff}") { t.removeFirst() }
        if eol == "\r\n" { t = t.replacingOccurrences(of: "\r\n", with: "\n") }
        guard t.hasPrefix("---\n") else { return nil }
        let rest = t.dropFirst(4)
        var lines: [String] = []
        var idx = rest.startIndex
        var closed = false
        var endsAtMarker = false
        var bodyStart = rest.endIndex
        while idx < rest.endIndex {
            let nl = rest[idx...].firstIndex(of: "\n")
            let lineEnd = nl ?? rest.endIndex
            let line = String(rest[idx..<lineEnd])
            if line.trimmingCharacters(in: .whitespaces) == "---" {
                closed = true
                if let nl { bodyStart = rest.index(after: nl) } else { endsAtMarker = true; bodyStart = rest.endIndex }
                break
            }
            lines.append(line)
            guard let nl else { break }
            idx = rest.index(after: nl)
        }
        guard closed else { return nil }
        self.front = lines
        self.body = String(rest[bodyStart...])
        self.eol = eol
        self.endsAtMarker = endsAtMarker
    }

    public func render() -> String {
        var s = "---\n" + front.map { $0 + "\n" }.joined() + "---" + (endsAtMarker && body.isEmpty ? "" : "\n") + body
        if eol == "\r\n" { s = s.replacingOccurrences(of: "\n", with: "\r\n") }
        return s
    }

    // MARK: 読む

    /// 最上位の項目の範囲(行番号)。項目の行と、その下に続く字下げ・`- ` の行。
    private func block(_ key: String, in lines: [String], indent: Int) -> Range<Int>? {
        let pad = String(repeating: " ", count: indent)
        var start: Int?
        for (i, l) in lines.enumerated() where l.hasPrefix(pad + key + ":") {
            // 同じ字下げで、キーの直後が ":" の行(`title2:` に当たらない)
            start = i; break
        }
        guard let s = start else { return nil }
        func continues(_ l: String) -> Bool {
            let isIndented = l.hasPrefix(pad + " ") || l.hasPrefix(pad + "\t")
            let isDash = l.hasPrefix(pad + "- ") || l == pad + "-"
            return indent == 0 ? (isIndented || isDash) : isIndented
        }
        var e = s + 1
        while e < lines.count {
            if continues(lines[e]) { e += 1; continue }
            // 空行は、そのあとにまだ続きがあれば(ブロックの文字列の途中の空行)ブロックの中
            if lines[e].trimmingCharacters(in: .whitespaces).isEmpty,
               let next = lines[(e + 1)...].first(where: { !$0.trimmingCharacters(in: .whitespaces).isEmpty }), continues(next) {
                e += 1; continue
            }
            break
        }
        return s..<e
    }

    private static func inline(_ line: String, key: String, indent: Int) -> String {
        var v = String(line.dropFirst(indent + key.count + 1)).trimmingCharacters(in: .whitespaces)
        if !(v.hasPrefix("\"") || v.hasPrefix("'")), let r = v.range(of: " #") { v = String(v[..<r.lowerBound]).trimmingCharacters(in: .whitespaces) }
        return v
    }

    public func scalar(_ key: String) -> String? {
        guard let r = block(key, in: front, indent: 0) else { return nil }
        return Self.scalarValue(lines: Array(front[r]), key: key, indent: 0)
    }

    /// 1 段下の項目(`watch.state` など)。
    public func nested(_ parent: String, _ key: String) -> String? {
        guard let pr = block(parent, in: front, indent: 0) else { return nil }
        let sub = Array(front[pr].dropFirst())
        guard let r = block(key, in: sub, indent: 2) else { return nil }
        return Self.scalarValue(lines: Array(sub[r]), key: key, indent: 2)
    }

    private static func scalarValue(lines: [String], key: String, indent: Int) -> String? {
        let v = inline(lines[0], key: key, indent: indent)
        let cont = lines.dropFirst().map { $0.trimmingCharacters(in: .whitespaces) }
        if v.isEmpty {
            if cont.first?.hasPrefix("-") == true { return nil }
            let joined = cont.joined(separator: " ")
            return joined.isEmpty ? nil : unquote(joined)
        }
        if v.hasPrefix("|") || v.hasPrefix(">") {
            return cont.joined(separator: v.hasPrefix("|") ? "\n" : " ")
        }
        let value = cont.isEmpty ? v : ([v] + cont).joined(separator: " ")
        if value == "null" || value == "~" { return nil }
        return unquote(value)
    }

    public func list(_ key: String) -> [String] {
        guard let r = block(key, in: front, indent: 0) else { return [] }
        let lines = Array(front[r])
        let v = Self.inline(lines[0], key: key, indent: 0)
        if v.hasPrefix("[") {
            let whole = ([v] + lines.dropFirst().map { $0.trimmingCharacters(in: .whitespaces) }).joined(separator: " ")
            return Self.flowItems(whole)
        }
        if !v.isEmpty { return [] }   // null など
        return lines.dropFirst().compactMap { l in
            let t = l.trimmingCharacters(in: .whitespaces)
            guard t.hasPrefix("-") else { return nil }
            let item = t.dropFirst().trimmingCharacters(in: .whitespaces)
            return item.isEmpty ? nil : Self.unquote(String(item))
        }
    }

    private static func flowItems(_ s: String) -> [String] {
        var t = s.trimmingCharacters(in: .whitespaces)
        guard t.hasPrefix("["), let end = t.lastIndex(of: "]") else { return [] }
        t = String(t[t.index(after: t.startIndex)..<end])
        var items: [String] = []
        var cur = ""
        var quote: Character?
        var escaped = false
        for ch in t {
            if let q = quote {
                cur.append(ch)
                if escaped { escaped = false } else if ch == "\\" && q == "\"" { escaped = true } else if ch == q { quote = nil }
            } else if ch == "\"" || ch == "'" {
                quote = ch; cur.append(ch)
            } else if ch == "," {
                items.append(cur); cur = ""
            } else {
                cur.append(ch)
            }
        }
        items.append(cur)
        return items.map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }.map(unquote)
    }

    static func unquote(_ s: String) -> String {
        let t = s.trimmingCharacters(in: .whitespaces)
        if t.count >= 2, t.hasPrefix("\""), t.hasSuffix("\"") {
            var out = ""
            var it = t.dropFirst().dropLast().makeIterator()
            while let c = it.next() {
                guard c == "\\", let n = it.next() else { out.append(c); continue }
                switch n {
                case "n": out.append("\n")
                case "t": out.append("\t")
                case "\"": out.append("\"")
                case "\\": out.append("\\")
                case "/": out.append("/")
                case "u", "x", "U":
                    let len = n == "u" ? 4 : n == "x" ? 2 : 8
                    var hex = ""
                    for _ in 0..<len { if let h = it.next() { hex.append(h) } }
                    if let v = UInt32(hex, radix: 16), let u = Unicode.Scalar(v) { out.unicodeScalars.append(u) }
                default: out.append("\\"); out.append(n)
                }
            }
            return out
        }
        if t.count >= 2, t.hasPrefix("'"), t.hasSuffix("'") {
            return String(t.dropFirst().dropLast()).replacingOccurrences(of: "''", with: "'")
        }
        return t
    }

    // MARK: 書く

    /// 値を YAML の 1 行に書く形にする。素のままで読み戻せないものは二重引用符で囲む。
    static func format(_ s: String, flow: Bool = false) -> String {
        let reserved: Set<String> = ["", "null", "~", "true", "false", "yes", "no", "on", "off", "y", "n"]
        let first = s.first
        let needsQuote = reserved.contains(s.lowercased())
            || s != s.trimmingCharacters(in: .whitespacesAndNewlines)
            || s.contains(": ") || s.contains(" #") || s.hasSuffix(":")
            || s.contains(where: { $0 == "\n" || $0 == "\t" || $0 == "\"" || $0 == "\\" || $0.unicodeScalars.first.map { $0.value < 0x20 } == true })
            || (first.map { "[]{}&*!|>'\"%@`#,-?:".contains($0) } ?? false)
            || (flow && s.contains(where: { ",[]{}".contains($0) }))
            || Double(s) != nil
            || (s.count >= 4 && s.first?.isNumber == true && s.contains("-") && s.contains(":"))   // 日時らしい形
        guard needsQuote else { return s }
        var out = "\""
        for c in s {
            switch c {
            case "\"": out += "\\\""
            case "\\": out += "\\\\"
            case "\n": out += "\\n"
            case "\t": out += "\\t"
            default: out.append(c)
            }
        }
        return out + "\""
    }

    /// 最上位の項目を 1 行の値に置き換える(無ければ末尾に足す)。nil は `null`。
    public mutating func setScalar(_ key: String, _ value: String?, timestamp: Bool = false) {
        let line = "\(key): " + (value.map { timestamp ? $0 : Self.format($0) } ?? "null")
        if let r = block(key, in: front, indent: 0) { front.replaceSubrange(r, with: [line]) } else { front.append(line) }
    }

    /// 最上位の項目を並びに置き換える。元が `[a, b]` の形なら同じ形で、そうでなければ ブロックの `- a`。
    public mutating func setList(_ key: String, _ values: [String], flow: Bool? = nil) {
        var asFlow = flow ?? false
        if flow == nil, let r = block(key, in: front, indent: 0) {
            asFlow = Self.inline(front[r.lowerBound], key: key, indent: 0).hasPrefix("[")
        }
        let lines: [String]
        if values.isEmpty {
            lines = ["\(key): []"]
        } else if asFlow {
            lines = ["\(key): [" + values.map { Self.format($0, flow: true) }.joined(separator: ", ") + "]"]
        } else {
            lines = ["\(key):"] + values.map { "  - " + Self.format($0) }
        }
        if let r = block(key, in: front, indent: 0) { front.replaceSubrange(r, with: lines) } else { front.append(contentsOf: lines) }
    }

    /// 1 段下の項目を置き換える。親が無ければ足す。親が `{...}` の形などで安全に直せないときは false。
    @discardableResult
    public mutating func setNested(_ parent: String, _ key: String, _ value: String?, timestamp: Bool = false) -> Bool {
        let line = "  \(key): " + (value.map { timestamp ? $0 : Self.format($0) } ?? "null")
        guard let pr = block(parent, in: front, indent: 0) else {
            front.append(contentsOf: ["\(parent):", line])
            return true
        }
        let head = Self.inline(front[pr.lowerBound], key: parent, indent: 0)
        if !head.isEmpty {
            guard head == "null" || head == "~" || head == "{}" else { return false }
            front.replaceSubrange(pr, with: ["\(parent):", line])
            return true
        }
        var sub = Array(front[pr].dropFirst())
        // 子の字下げが 2 でない(4 など)形は、重複する項目を作ってしまうので直さない
        if let first = sub.first(where: { !$0.trimmingCharacters(in: .whitespaces).isEmpty }), !first.hasPrefix("  ") || first.hasPrefix("   ") { return false }
        if let r = block(key, in: sub, indent: 2) { sub.replaceSubrange(r, with: [line]) } else { sub.append(line) }
        front.replaceSubrange(pr, with: [front[pr.lowerBound]] + sub)
        return true
    }
}
