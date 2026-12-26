import XCTest
@testable import TerrierKit

final class MarkdownFileTests: XCTestCase {
    let sample = """
    ---
    id: 01jeq3m7k2x9v4t8b6n0c1d5fh
    type: clip
    title: 元の題
    collections:
      - 01hx2kq8w3e5r7t9y1v3j5m7pa
    tags: [機械学習, 推論]
    status: inbox
    archived: null
    updated: 2026-12-07T09:12:33+09:00
    capture:
      state: done
      error: null
    unknown_field: 知らない項目は消さずに残す   # 注釈
    ---
    ## メモ

    本文。
    """

    func testRoundTripIsByteExact() throws {
        let f = try XCTUnwrap(MarkdownFile(parsing: sample))
        XCTAssertEqual(f.render(), sample)
        let crlf = sample.replacingOccurrences(of: "\n", with: "\r\n")
        XCTAssertEqual(MarkdownFile(parsing: crlf)?.render(), crlf)
    }

    func testReadsValues() throws {
        let f = try XCTUnwrap(MarkdownFile(parsing: sample))
        XCTAssertEqual(f.scalar("title"), "元の題")
        XCTAssertEqual(f.scalar("status"), "inbox")
        XCTAssertNil(f.scalar("archived"))
        XCTAssertEqual(f.list("tags"), ["機械学習", "推論"])
        XCTAssertEqual(f.list("collections"), ["01hx2kq8w3e5r7t9y1v3j5m7pa"])
        XCTAssertEqual(f.nested("capture", "state"), "done")
        XCTAssertNil(f.nested("capture", "error"))
        XCTAssertEqual(f.scalar("unknown_field"), "知らない項目は消さずに残す")
        XCTAssertNil(f.scalar("tit"), "前方一致で別の項目に当たらない")
    }

    func testEditingTouchesOnlyTheChosenLines() throws {
        var f = try XCTUnwrap(MarkdownFile(parsing: sample))
        f.setScalar("title", "新しい題: 副題")
        f.setList("tags", ["機械学習", "新しい", "a, b"])
        f.setList("collections", [])
        f.setScalar("status", "archived")
        f.setScalar("archived", "2026-12-08T10:00:00+09:00", timestamp: true)
        f.setNested("watch", "state", "watched")
        f.body = "## メモ\n\n直した。"
        let out = f.render()
        XCTAssertTrue(out.contains("title: \"新しい題: 副題\"\n"))
        XCTAssertTrue(out.contains("tags: [機械学習, 新しい, \"a, b\"]\n"), "元が [..] の形なら同じ形で書く")
        XCTAssertTrue(out.contains("collections: []\n"))
        XCTAssertTrue(out.contains("unknown_field: 知らない項目は消さずに残す   # 注釈\n"), "知らない項目と注釈はそのまま")
        XCTAssertTrue(out.contains("capture:\n  state: done\n  error: null\n"))
        XCTAssertTrue(out.contains("watch:\n  state: watched\n"))
        let again = try XCTUnwrap(MarkdownFile(parsing: out))
        XCTAssertEqual(again.scalar("title"), "新しい題: 副題")
        XCTAssertEqual(again.list("tags"), ["機械学習", "新しい", "a, b"])
        XCTAssertEqual(again.scalar("archived"), "2026-12-08T10:00:00+09:00")
    }

    func testBlockListIsKeptAsBlock() throws {
        var f = try XCTUnwrap(MarkdownFile(parsing: sample))
        f.setList("collections", ["a", "b"])
        XCTAssertTrue(f.render().contains("collections:\n  - a\n  - b\ntags:"))
    }

    func testValuesThatNeedQuotingSurvive() throws {
        for v in ["true", "null", "123", "# 見出し", "- x", "a: b", " 前後 ", "2026-12-07T09:12:33+09:00", "引用 \"符\" と \\ と\n改行"] {
            var f = try XCTUnwrap(MarkdownFile(parsing: sample))
            f.setScalar("title", v)
            let back = try XCTUnwrap(MarkdownFile(parsing: f.render()))
            XCTAssertEqual(back.scalar("title"), v, v)
        }
    }

    func testNestedFlowParentIsRefused() throws {
        var f = try XCTUnwrap(MarkdownFile(parsing: "---\nwatch: {state: unwatched, at: null}\n---\n"))
        XCTAssertFalse(f.setNested("watch", "state", "watched"))
    }

    func testBlankLineInsideBlockScalarStaysInTheBlock() throws {
        var f = try XCTUnwrap(MarkdownFile(parsing: "---\ntitle: |\n  行1\n\n  行2\nstatus: inbox\n---\n"))
        XCTAssertEqual(f.scalar("title"), "行1\n\n行2")
        f.setScalar("title", "新")
        XCTAssertEqual(f.render(), "---\ntitle: 新\nstatus: inbox\n---\n")
    }

    func testNestedWithFourSpaceIndentIsRefused() throws {
        var f = try XCTUnwrap(MarkdownFile(parsing: "---\nwatch:\n    state: unwatched\n---\n"))
        XCTAssertFalse(f.setNested("watch", "state", "watched"))
    }

    func testNotAnItem() {
        XCTAssertNil(MarkdownFile(parsing: "# ただの文書\n"))
        XCTAssertNil(MarkdownFile(parsing: "---\ntitle: 閉じていない\n"))
    }
}

final class Merge3Tests: XCTestCase {
    func testSetMergeAppliesBothSides() {
        XCTAssertEqual(Merge3.set(base: ["a", "b"], mine: ["a", "b", "c"], theirs: ["b", "d"]).sorted(), ["b", "c", "d"])
        XCTAssertEqual(Merge3.set(base: ["a"], mine: [], theirs: ["a", "x"]), ["x"])
    }

    func testLinesNonOverlappingChangesMerge() {
        let base = ["1", "2", "3", "4", "5"]
        let r = Merge3.lines(base: base, mine: ["1", "二", "3", "4", "5"], theirs: ["1", "2", "3", "4", "五"])
        XCTAssertEqual(r, .init(lines: ["1", "二", "3", "4", "五"], conflict: false))
    }

    func testLinesSameChangeOnBothSides() {
        let r = Merge3.lines(base: ["a", "b"], mine: ["a", "B"], theirs: ["a", "B"])
        XCTAssertFalse(r.conflict)
        XCTAssertEqual(r.lines, ["a", "B"])
    }

    func testLinesInsertionsAtDifferentPlaces() {
        let r = Merge3.lines(base: ["a", "b", "c"], mine: ["x", "a", "b", "c"], theirs: ["a", "b", "c", "y"])
        XCTAssertEqual(r, .init(lines: ["x", "a", "b", "c", "y"], conflict: false))
    }

    func testLinesConflictKeepsMine() {
        let r = Merge3.lines(base: ["a", "b", "c"], mine: ["a", "手元", "c"], theirs: ["a", "相手", "c"])
        XCTAssertTrue(r.conflict)
        XCTAssertEqual(r.lines, ["a", "手元", "c"])
    }

    func testHugeDifferingRegionsFallBackToConflict() {
        let base = (0..<3000).map { "行\($0)" }
        let mine = (0..<3000).map { "手元\($0)" }
        let theirs = (0..<3000).map { "相手\($0)" }
        let r = Merge3.lines(base: base, mine: mine, theirs: theirs)
        XCTAssertTrue(r.conflict)
        XCTAssertEqual(r.lines, mine)
    }

    func testDeleteAndEditElsewhere() {
        let r = Merge3.lines(base: ["a", "b", "c", "d"], mine: ["a", "c", "d"], theirs: ["a", "b", "c", "D"])
        XCTAssertEqual(r, .init(lines: ["a", "c", "D"], conflict: false))
    }
}

final class ItemStoreTests: XCTestCase {
    var root: URL!
    let rel = "items/clip/2026/12/x.md"
    let original = """
    ---
    id: 01jeq3m7k2x9v4t8b6n0c1d5fh
    type: video
    title: 元の題
    tags: [a]
    collections: []
    status: inbox
    archived: null
    updated: 2026-12-07T09:12:33+09:00
    watch:
      state: unwatched
      at: null
      by: null
    mystery: そのまま
    ---
    1行目
    2行目
    3行目
    """

    override func setUpWithError() throws {
        root = FileManager.default.temporaryDirectory.appendingPathComponent("terrier-edit-\(UUID().uuidString)")
        let f = root.appendingPathComponent(rel)
        try FileManager.default.createDirectory(at: f.deletingLastPathComponent(), withIntermediateDirectories: true)
        try original.write(to: f, atomically: true, encoding: .utf8)
    }

    override func tearDownWithError() throws { try? FileManager.default.removeItem(at: root) }

    func read() throws -> String { try String(contentsOf: root.appendingPathComponent(rel), encoding: .utf8) }
    func write(_ s: String) throws { try s.write(to: root.appendingPathComponent(rel), atomically: true, encoding: .utf8) }

    func testNothingChangedWritesNothing() throws {
        let base = try ItemStore.load(root: root, path: rel)
        XCTAssertEqual(try ItemStore.save(root: root, path: rel, base: base, mine: base), .unchanged)
        XCTAssertEqual(try read(), original)
    }

    func testSavesOnlyWhatChanged() throws {
        let base = try ItemStore.load(root: root, path: rel)
        var mine = base
        mine.title = "新しい題"
        mine.tags = ["a", "b"]
        let now = Date(timeIntervalSince1970: 1_796_000_000)
        XCTAssertEqual(try ItemStore.save(root: root, path: rel, base: base, mine: mine, now: now, device: "test"), .saved(merged: false))
        let out = try read()
        XCTAssertTrue(out.contains("title: 新しい題\n"))
        XCTAssertTrue(out.contains("tags: [a, b]\n"))
        XCTAssertTrue(out.contains("mystery: そのまま\n"))
        XCTAssertTrue(out.contains("updated: \(ItemStore.iso(now))\n"))
        XCTAssertTrue(out.hasSuffix("---\n1行目\n2行目\n3行目"))
        XCTAssertTrue(out.contains("status: inbox\n"), "触っていない項目はそのまま")
    }

    func testArchiveAndWatchSetTheirOwnKeys() throws {
        let base = try ItemStore.load(root: root, path: rel)
        var mine = base
        mine.status = "archived"
        mine.watchState = "watched"
        _ = try ItemStore.save(root: root, path: rel, base: base, mine: mine)
        let f = try XCTUnwrap(MarkdownFile(parsing: try read()))
        XCTAssertEqual(f.scalar("status"), "archived")
        XCTAssertNotNil(f.scalar("archived"))
        XCTAssertEqual(f.nested("watch", "state"), "watched")
        XCTAssertNotNil(f.nested("watch", "at"))
        XCTAssertEqual(f.nested("watch", "by"), "app")
        XCTAssertEqual(f.scalar("mystery"), "そのまま")
    }

    func testOtherWriterChangesAreMerged() throws {
        let base = try ItemStore.load(root: root, path: rel)
        // 読み込んだあとに、別の書き手がタグと本文の最後の行を変えた
        try write(original.replacingOccurrences(of: "tags: [a]", with: "tags: [a, 相手]").replacingOccurrences(of: "3行目", with: "3行目(相手)"))
        var mine = base
        mine.tags = ["a", "手元"]
        mine.body = base.body.replacingOccurrences(of: "1行目", with: "1行目(手元)")
        XCTAssertEqual(try ItemStore.save(root: root, path: rel, base: base, mine: mine), .saved(merged: true))
        let f = try XCTUnwrap(MarkdownFile(parsing: try read()))
        XCTAssertEqual(Set(f.list("tags")), ["a", "手元", "相手"])
        XCTAssertEqual(f.body, "1行目(手元)\n2行目\n3行目(相手)")
        XCTAssertFalse(FileManager.default.fileExists(atPath: root.appendingPathComponent("conflicts").path))
    }

    func testBodyConflictKeepsMineAndStoresTheirs() throws {
        let base = try ItemStore.load(root: root, path: rel)
        let theirsText = original.replacingOccurrences(of: "2行目", with: "2行目(相手)")
        try write(theirsText)
        var mine = base
        mine.body = base.body.replacingOccurrences(of: "2行目", with: "2行目(手元)")
        guard case .savedWithConflict(let copy) = try ItemStore.save(root: root, path: rel, base: base, mine: mine, device: "my mac") else { return XCTFail("衝突のはず") }
        XCTAssertTrue(copy.hasPrefix("conflicts/01jeq3m7k2x9v4t8b6n0c1d5fh-"))
        XCTAssertTrue(copy.hasSuffix("-my-mac.md"))
        XCTAssertEqual(try String(contentsOf: root.appendingPathComponent(copy), encoding: .utf8), theirsText)
        XCTAssertTrue(try read().contains("2行目(手元)"))
    }

    func testWatchOnlyDoesNotMoveUpdated() throws {
        let base = try ItemStore.load(root: root, path: rel)
        var mine = base
        mine.watchState = "watched"
        XCTAssertEqual(try ItemStore.save(root: root, path: rel, base: base, mine: mine), .saved(merged: false))
        let f = try XCTUnwrap(MarkdownFile(parsing: try read()))
        XCTAssertEqual(f.nested("watch", "state"), "watched")
        XCTAssertEqual(f.scalar("updated"), "2026-12-07T09:12:33+09:00", "視聴済みだけでは updated を進めない")
        mine.title = "題も変えた"
        _ = try ItemStore.save(root: root, path: rel, base: try ItemStore.load(root: root, path: rel), mine: mine)
        XCTAssertNotEqual(try XCTUnwrap(MarkdownFile(parsing: try read())).scalar("updated"), "2026-12-07T09:12:33+09:00")
    }

    func testHostileIdCannotWriteOutsideTheRoot() throws {
        try write(original.replacingOccurrences(of: "id: 01jeq3m7k2x9v4t8b6n0c1d5fh", with: "id: ../../escape"))
        let base = try ItemStore.load(root: root, path: rel)
        try write(try read().replacingOccurrences(of: "2行目", with: "2行目(相手)"))
        var mine = base
        mine.body = base.body.replacingOccurrences(of: "2行目", with: "2行目(手元)")
        guard case .savedWithConflict(let copy) = try ItemStore.save(root: root, path: rel, base: base, mine: mine) else { return XCTFail() }
        XCTAssertTrue(copy.hasPrefix("conflicts/"))
        XCTAssertFalse(copy.dropFirst("conflicts/".count).contains("/"), copy)
        XCTAssertFalse(copy.contains(".."))
        XCTAssertFalse(FileManager.default.fileExists(atPath: root.deletingLastPathComponent().appendingPathComponent("escape").path))
    }

    func testTwoConflictsInOneSecondKeepBothCopies() throws {
        let now = Date(timeIntervalSince1970: 1_796_000_000)
        var copies: [String] = []
        for n in 1...2 {
            try write(original)
            let base = try ItemStore.load(root: root, path: rel)
            try write(original.replacingOccurrences(of: "2行目", with: "2行目(相手\(n))"))
            var mine = base
            mine.body = base.body.replacingOccurrences(of: "2行目", with: "2行目(手元)")
            guard case .savedWithConflict(let c) = try ItemStore.save(root: root, path: rel, base: base, mine: mine, now: now, device: "d") else { return XCTFail() }
            copies.append(c)
        }
        XCTAssertEqual(Set(copies).count, 2)
        XCTAssertTrue(try String(contentsOf: root.appendingPathComponent(copies[0]), encoding: .utf8).contains("相手1"))
    }

    func testTagsKeepSpacesAndSplitOnCommas() {
        XCTAssertEqual(EditableItem.parseTags("machine learning, 推論、swift,, swift"), ["machine learning", "推論", "swift"])
        XCTAssertEqual(EditableItem.parseTags("a, "), ["a"])
        XCTAssertEqual(EditableItem.parseTags(""), [])
    }

    func testRefusesPathsOutsideTheRoot() {
        XCTAssertThrowsError(try ItemStore.load(root: root, path: "../outside.md"))
    }
}

final class MarkdownBlocksTests: XCTestCase {
    func testBlocks() {
        let md = """
        # 見出し

        段落の 1 行目
        段落の 2 行目

        - 一つ
        - 二つ

        1. 番号
        2. 番号 2

        > 引用

        ```swift
        let x = 1

        ```

        ---
        """
        XCTAssertEqual(MarkdownBlocks.parse(md), [
            .heading(level: 1, text: "見出し"),
            .paragraph("段落の 1 行目\n段落の 2 行目"),
            .bullets(["一つ", "二つ"]),
            .numbered(["番号", "番号 2"]),
            .quote("引用"),
            .code(language: "swift", text: "let x = 1\n"),
            .rule,
        ])
    }

    func testHashWithoutSpaceIsAParagraph() {
        XCTAssertEqual(MarkdownBlocks.parse("#タグ"), [.paragraph("#タグ")])
    }
}

final class SchemaExampleTests: XCTestCase {
    /// schema/examples/ の見本(Go 側の試験が schema に照らしている)が、アプリの読み書きで壊れないこと。
    private func example(_ name: String) throws -> String {
        let root = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
            .deletingLastPathComponent().deletingLastPathComponent()
        return try String(contentsOf: root.appendingPathComponent("schema/examples/\(name)"), encoding: .utf8)
    }

    func testXPostExampleReads() throws {
        let text = try example("x-post.md")
        let f = try XCTUnwrap(MarkdownFile(parsing: text))
        XCTAssertEqual(f.render(), text, "読んで書き戻しても 1 バイトも変わらない")
        XCTAssertEqual(f.scalar("type"), "clip")
        XCTAssertEqual(f.scalar("site"), "x.com")
        XCTAssertEqual(f.nested("x", "id"), "1869000000000000000", "19 桁の id は文字列のまま")
        XCTAssertEqual(f.nested("x", "username"), "someone")
        XCTAssertEqual(f.nested("x", "source"), "api")
        XCTAssertEqual(f.nested("x", "state"), "active")
        XCTAssertNil(f.nested("x", "reply_to"))
    }

    func testXPostUnreadableExampleReads() throws {
        let text = try example("x-post-unreadable.md")
        var f = try XCTUnwrap(MarkdownFile(parsing: text))
        XCTAssertEqual(f.render(), text, "読んで書き戻しても 1 バイトも変わらない")
        XCTAssertEqual(f.nested("x", "state"), "unreadable", "X が読めないと答えた投稿は印だけで、本文は残る")
        XCTAssertEqual(f.nested("x", "id"), "1869000000000000002")
        f.setList("tags", ["あとで"])
        let out = f.render()
        XCTAssertTrue(out.contains("  state: unreadable\n"), "x.state は触らない")
        XCTAssertTrue(out.contains("投稿の全文。"), "本文は触らない")
    }

    func testEditingAnXPostKeepsTheXBlock() throws {
        var f = try XCTUnwrap(MarkdownFile(parsing: try example("x-post.md")))
        f.setList("tags", ["推論"])
        f.setScalar("status", "archived")
        f.body = f.body + "\n追記。\n"
        let out = f.render()
        XCTAssertTrue(out.contains("x:\n  id: \"1869000000000000000\"\n  author_id: \"123456\"\n"), "x の項目は触らない")
        let again = try XCTUnwrap(MarkdownFile(parsing: out))
        XCTAssertEqual(again.nested("x", "id"), "1869000000000000000")
        XCTAssertEqual(again.scalar("status"), "archived")
    }
}

final class SummaryExampleTests: XCTestCase {
    /// 要約つきの見本。`summary` と `## 要約` を、アプリの読み書きが壊さず、節の順(メモ・要約・本文)を保つこと。
    func testSummaryExampleSurvivesAnEdit() throws {
        let root = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
            .deletingLastPathComponent().deletingLastPathComponent()
        let text = try String(contentsOf: root.appendingPathComponent("schema/examples/x-post-summary.md"), encoding: .utf8)
        var f = try XCTUnwrap(MarkdownFile(parsing: text))
        XCTAssertEqual(f.render(), text, "読んで書き戻しても 1 バイトも変わらない")
        XCTAssertEqual(f.nested("summary", "state"), "draft")
        XCTAssertEqual(f.nested("summary", "by"), "claude")
        XCTAssertEqual(f.nested("x", "id"), "1869000000000000000")
        f.setList("tags", ["推論"])
        let out = f.render()
        XCTAssertTrue(out.contains("summary:\n  state: draft\n  by: claude\n  model: claude-sonnet-5-5\n"), "summary は触らない")
        let heads = out.split(separator: "\n").filter { $0.hasPrefix("## ") }
        XCTAssertEqual(heads, ["## メモ", "## 要約", "## 本文"])
    }

    /// 元の投稿が X で読めなくなった資料の見本。`x.state: unavailable` と、残された手直し済みの要約(`summary.source_removed`)を、
    /// アプリの読み書きが壊さないこと。
    func testUnavailableExampleSurvivesAnEdit() throws {
        let root = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
            .deletingLastPathComponent().deletingLastPathComponent()
        let text = try String(contentsOf: root.appendingPathComponent("schema/examples/x-post-unavailable.md"), encoding: .utf8)
        var f = try XCTUnwrap(MarkdownFile(parsing: text))
        XCTAssertEqual(f.render(), text, "読んで書き戻しても 1 バイトも変わらない")
        XCTAssertEqual(f.nested("x", "state"), "unavailable")
        XCTAssertEqual(f.nested("summary", "state"), "edited")
        XCTAssertEqual(f.nested("summary", "source_removed"), "2027-01-28T05:20:30+09:00")
        f.setList("tags", ["あとで"])
        let out = f.render()
        XCTAssertTrue(out.contains("  source_removed: 2027-01-28T05:20:30+09:00\n"), "source_removed は触らない")
        XCTAssertTrue(out.contains("X で消されたか非公開になった(2027-01-28 に確かめた)。"))
    }
}
