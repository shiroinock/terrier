import Foundation

/// 3 方向マージ(元・手元・相手)。保存のときに、読み込んだあとにファイルが変わっていた場合に使う。
public enum Merge3 {
    public struct LinesResult: Equatable, Sendable {
        public var lines: [String]
        public var conflict: Bool
    }

    /// 集合のマージ。元から消えたものと、足されたものを、両方当てる。並びは相手のものに、足された分を後ろへ。
    public static func set(base: [String], mine: [String], theirs: [String]) -> [String] {
        let b = Set(base), m = Set(mine), t = Set(theirs)
        let removed = b.subtracting(m).union(b.subtracting(t))
        var out = theirs.filter { !removed.contains($0) }
        for x in mine where !b.contains(x) && !out.contains(x) { out.append(x) }
        for x in theirs where !b.contains(x) && !out.contains(x) { out.append(x) }
        return out
    }

    /// 1 つの値のマージ。片方だけが変えたらその値。両方が変えていたら、手元が新しい(いま保存する)ので手元。
    public static func value<T: Equatable>(base: T, mine: T, theirs: T) -> T {
        if mine == base { return theirs }
        return mine
    }

    /// 行ごとの 3 方向マージ。同じ所を別々に変えていたら conflict(行は手元の版)。
    public static func lines(base: [String], mine: [String], theirs: [String]) -> LinesResult {
        if mine == theirs { return LinesResult(lines: mine, conflict: false) }
        if mine == base { return LinesResult(lines: theirs, conflict: false) }
        if theirs == base { return LinesResult(lines: mine, conflict: false) }
        guard let a = hunks(base: base, other: mine), let b = hunks(base: base, other: theirs) else {
            return LinesResult(lines: mine, conflict: true)   // 差分が大きすぎて計算できない(混ぜずに両方の版を残す)
        }
        var out: [String] = []
        var pos = 0
        var i = 0, j = 0
        while i < a.count || j < b.count {
            let ha = i < a.count ? a[i] : nil
            let hb = j < b.count ? b[j] : nil
            // 先に来る方を取る(同じ位置なら、重なりの検査へ)
            if let ha, let hb, overlaps(ha, hb) {
                if ha.start == hb.start && ha.end == hb.end && ha.lines == hb.lines {
                    out += base[pos..<ha.start]; out += ha.lines; pos = ha.end; i += 1; j += 1
                    continue
                }
                return LinesResult(lines: mine, conflict: true)
            }
            let takeA: Bool
            if let ha, let hb { takeA = ha.start < hb.start || (ha.start == hb.start && ha.end <= hb.end) } else { takeA = ha != nil }
            let h = takeA ? ha! : hb!
            out += base[pos..<h.start]; out += h.lines; pos = h.end
            if takeA { i += 1 } else { j += 1 }
        }
        out += base[pos...]
        return LinesResult(lines: out, conflict: false)
    }

    public static func text(base: String, mine: String, theirs: String) -> (text: String, conflict: Bool) {
        func split(_ s: String) -> [String] { s.isEmpty ? [] : s.components(separatedBy: "\n") }
        let r = lines(base: split(base), mine: split(mine), theirs: split(theirs))
        return (r.lines.joined(separator: "\n"), r.conflict)
    }

    // MARK: 内部

    struct Hunk: Equatable { var start: Int; var end: Int; var lines: [String] }   // base[start..<end] を lines に置き換える

    private static func overlaps(_ x: Hunk, _ y: Hunk) -> Bool {
        // 範囲が重なる、または同じ位置への挿入どうし(順序が決められない)
        if x.start == x.end && y.start == y.end { return x.start == y.start }
        if x.start == x.end { return x.start > y.start && x.start < y.end }
        if y.start == y.end { return y.start > x.start && y.start < x.end }
        return x.start < y.end && y.start < x.end
    }

    /// base から other への変更を、base の範囲の置き換えの並びにする(LCS)。
    /// 変わった範囲が大きすぎる(表が 4 百万を超える)ときは nil。
    static func hunks(base: [String], other: [String]) -> [Hunk]? {
        let n = base.count, m = other.count
        // 先頭と末尾の共通部分は外す(長い文書の計算を小さくする)
        var pre = 0
        while pre < n, pre < m, base[pre] == other[pre] { pre += 1 }
        var suf = 0
        while suf < n - pre, suf < m - pre, base[n - 1 - suf] == other[m - 1 - suf] { suf += 1 }
        let bn = n - pre - suf, om = m - pre - suf
        if bn == 0 && om == 0 { return [] }
        if bn * om > 4_000_000 { return nil }
        let b = Array(base[pre..<(n - suf)]), o = Array(other[pre..<(m - suf)])
        var lcs = [[Int32]](repeating: [Int32](repeating: 0, count: om + 1), count: bn + 1)
        if bn > 0 && om > 0 {
            for i in stride(from: bn - 1, through: 0, by: -1) {
                for j in stride(from: om - 1, through: 0, by: -1) {
                    lcs[i][j] = b[i] == o[j] ? lcs[i + 1][j + 1] + 1 : max(lcs[i + 1][j], lcs[i][j + 1])
                }
            }
        }
        var out: [Hunk] = []
        var i = 0, j = 0
        var cur: Hunk?
        func flush() { if let c = cur { out.append(c); cur = nil } }
        while i < bn || j < om {
            if i < bn, j < om, b[i] == o[j] {
                flush(); i += 1; j += 1
            } else if j < om, i == bn || lcs[i][j + 1] >= lcs[i + 1][j] {
                if cur == nil { cur = Hunk(start: pre + i, end: pre + i, lines: []) }
                cur!.lines.append(o[j]); j += 1
            } else {
                if cur == nil { cur = Hunk(start: pre + i, end: pre + i, lines: []) }
                cur!.end = pre + i + 1; i += 1
            }
        }
        flush()
        return out
    }
}
