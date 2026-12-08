import SwiftUI
import TerrierKit

/// 本文の Markdown の表示。ブロックに分けて並べ、行内の記法は AttributedString に任せる。
struct MarkdownView: View {
    let markdown: String

    var body: some View {
        let blocks = MarkdownBlocks.parse(markdown)
        VStack(alignment: .leading, spacing: 12) {
            ForEach(Array(blocks.enumerated()), id: \.offset) { _, block in
                view(for: block)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .textSelection(.enabled)
        // 本文の中のリンクも、http・https だけを開く(同期されたフォルダの値なので、`file:` などは開かない)
        .environment(\.openURL, OpenURLAction { url in
            ["http", "https"].contains(url.scheme?.lowercased()) ? .systemAction : .discarded
        })
    }

    private static func inline(_ s: String) -> AttributedString {
        let opts = AttributedString.MarkdownParsingOptions(interpretedSyntax: .inlineOnlyPreservingWhitespace)
        return (try? AttributedString(markdown: s, options: opts)) ?? AttributedString(s)
    }

    @ViewBuilder private func view(for block: MarkdownBlock) -> some View {
        switch block {
        case .heading(let level, let text):
            Text(Self.inline(text))
                .font(level == 1 ? .title2.weight(.semibold) : level == 2 ? .title3.weight(.semibold) : .headline)
                .foregroundStyle(Lievre.text)
                .padding(.top, level <= 2 ? 6 : 2)
        case .paragraph(let text):
            Text(Self.inline(text)).font(.body).lineSpacing(5).foregroundStyle(Lievre.text)
        case .bullets(let items):
            VStack(alignment: .leading, spacing: 4) {
                ForEach(Array(items.enumerated()), id: \.offset) { _, t in
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        Text("•").foregroundStyle(Lievre.subtle)
                        Text(Self.inline(t)).lineSpacing(4)
                    }
                }
            }
        case .numbered(let items):
            VStack(alignment: .leading, spacing: 4) {
                ForEach(Array(items.enumerated()), id: \.offset) { i, t in
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        Text("\(i + 1).").foregroundStyle(Lievre.subtle).monospacedDigit()
                        Text(Self.inline(t)).lineSpacing(4)
                    }
                }
            }
        case .quote(let text):
            HStack(spacing: 10) {
                Rectangle().fill(Lievre.border).frame(width: 3)
                Text(Self.inline(text)).foregroundStyle(Lievre.muted).lineSpacing(4)
            }
        case .code(_, let text):
            ScrollView(.horizontal) {
                Text(text).font(.system(.callout, design: .monospaced)).padding(10)
            }
            .background(Lievre.surfaceSunken, in: RoundedRectangle(cornerRadius: 6))
        case .rule:
            Divider()
        }
    }
}
