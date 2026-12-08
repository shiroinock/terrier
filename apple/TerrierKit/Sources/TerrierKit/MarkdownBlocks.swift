import Foundation

/// 本文の Markdown を、画面に並べるブロックに分ける。行内(強調・リンク・コード)は画面側で `AttributedString` に任せる。
/// 全部の記法は扱わない(見出し・段落・箇条書き・番号つきの並び・引用・コードブロック・区切り線)。
public enum MarkdownBlock: Equatable, Sendable {
    case heading(level: Int, text: String)
    case paragraph(String)
    case bullets([String])
    case numbered([String])
    case quote(String)
    case code(language: String?, text: String)
    case rule
}

public enum MarkdownBlocks {
    public static func parse(_ markdown: String) -> [MarkdownBlock] {
        let lines = markdown.replacingOccurrences(of: "\r\n", with: "\n").components(separatedBy: "\n")
        var out: [MarkdownBlock] = []
        var para: [String] = []
        var i = 0

        func flushParagraph() {
            if !para.isEmpty { out.append(.paragraph(para.joined(separator: "\n"))); para = [] }
        }
        func isBullet(_ l: String) -> Bool { l.hasPrefix("- ") || l.hasPrefix("* ") || l.hasPrefix("+ ") }
        func numberedText(_ l: String) -> String? {
            guard let dot = l.firstIndex(of: "."), l[..<dot].allSatisfy(\.isNumber), !l[..<dot].isEmpty else { return nil }
            let rest = l[l.index(after: dot)...]
            return rest.hasPrefix(" ") ? rest.trimmingCharacters(in: .whitespaces) : nil
        }

        while i < lines.count {
            let line = lines[i]
            let t = line.trimmingCharacters(in: .whitespaces)
            if t.hasPrefix("```") || t.hasPrefix("~~~") {
                flushParagraph()
                let fence = String(t.prefix(3))
                let lang = t.dropFirst(3).trimmingCharacters(in: .whitespaces)
                var code: [String] = []
                i += 1
                while i < lines.count, !lines[i].trimmingCharacters(in: .whitespaces).hasPrefix(fence) { code.append(lines[i]); i += 1 }
                out.append(.code(language: lang.isEmpty ? nil : lang, text: code.joined(separator: "\n")))
                i += 1
                continue
            }
            if t.isEmpty { flushParagraph(); i += 1; continue }
            if t.count >= 3, t.allSatisfy({ $0 == "-" || $0 == "*" || $0 == "_" }), Set(t).count == 1 {
                flushParagraph(); out.append(.rule); i += 1; continue
            }
            if t.hasPrefix("#") {
                let level = t.prefix(while: { $0 == "#" }).count
                if level <= 6, t.dropFirst(level).hasPrefix(" ") {
                    flushParagraph()
                    out.append(.heading(level: level, text: t.dropFirst(level).trimmingCharacters(in: .whitespaces)))
                    i += 1; continue
                }
            }
            if isBullet(t) {
                flushParagraph()
                var items: [String] = []
                while i < lines.count, isBullet(lines[i].trimmingCharacters(in: .whitespaces)) {
                    items.append(String(lines[i].trimmingCharacters(in: .whitespaces).dropFirst(2))); i += 1
                }
                out.append(.bullets(items)); continue
            }
            if numberedText(t) != nil {
                flushParagraph()
                var items: [String] = []
                while i < lines.count, let n = numberedText(lines[i].trimmingCharacters(in: .whitespaces)) { items.append(n); i += 1 }
                out.append(.numbered(items)); continue
            }
            if t.hasPrefix(">") {
                flushParagraph()
                var q: [String] = []
                while i < lines.count, lines[i].trimmingCharacters(in: .whitespaces).hasPrefix(">") {
                    q.append(lines[i].trimmingCharacters(in: .whitespaces).dropFirst().trimmingCharacters(in: .whitespaces)); i += 1
                }
                out.append(.quote(q.joined(separator: "\n"))); continue
            }
            para.append(t)
            i += 1
        }
        flushParagraph()
        return out
    }
}
