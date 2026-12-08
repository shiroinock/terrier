import Foundation

/// frontmatter の日時(ISO 8601、時差つき)を、一覧に出す短い形にする。
public enum DateText {
    private static let parsers: [ISO8601DateFormatter] = {
        let a = ISO8601DateFormatter()
        a.formatOptions = [.withInternetDateTime]
        let b = ISO8601DateFormatter()
        b.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return [a, b]
    }()

    public static func parse(_ s: String) -> Date? {
        for p in parsers { if let d = p.date(from: s) { return d } }
        return nil
    }

    /// 今日なら時刻、今年なら月日、それより前は年月日。読めなければそのまま。
    public static func short(_ s: String, now: Date = Date(), calendar: Calendar = .current) -> String {
        guard let d = parse(s) else { return s }
        let f = DateFormatter()
        f.locale = Locale(identifier: "ja_JP")
        f.calendar = calendar
        f.timeZone = calendar.timeZone
        if calendar.isDate(d, inSameDayAs: now) {
            f.dateFormat = "H:mm"
        } else if calendar.component(.year, from: d) == calendar.component(.year, from: now) {
            f.dateFormat = "M月d日"
        } else {
            f.dateFormat = "yyyy年M月d日"
        }
        return f.string(from: d)
    }

    /// 動画の長さ(秒)を 1:02:03 / 8:32 の形に。
    public static func duration(_ seconds: Int) -> String {
        let h = seconds / 3600, m = (seconds % 3600) / 60, s = seconds % 60
        return h > 0 ? String(format: "%d:%02d:%02d", h, m, s) : String(format: "%d:%02d", m, s)
    }
}
