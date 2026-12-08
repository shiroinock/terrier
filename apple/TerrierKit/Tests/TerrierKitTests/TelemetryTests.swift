import XCTest
@testable import TerrierKit

/// 偽の送り先: URLSession に差して、届いたリクエストを溜める
final class FakeCollector: URLProtocol {
    nonisolated(unsafe) static var requests: [(url: URL, headers: [String: String], body: Data)] = []
    static let lock = NSLock()

    static func session() -> URLSession {
        let c = URLSessionConfiguration.ephemeral
        c.protocolClasses = [FakeCollector.self]
        return URLSession(configuration: c)
    }

    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func startLoading() {
        var body = request.httpBody ?? Data()
        if let s = request.httpBodyStream {
            s.open(); defer { s.close() }
            var buf = [UInt8](repeating: 0, count: 4096)
            while s.hasBytesAvailable { let n = s.read(&buf, maxLength: buf.count); if n <= 0 { break }; body.append(buf, count: n) }
        }
        FakeCollector.lock.lock()
        FakeCollector.requests.append((request.url!, request.allHTTPHeaderFields ?? [:], body))
        FakeCollector.lock.unlock()
        let r = HTTPURLResponse(url: request.url!, statusCode: 200, httpVersion: nil, headerFields: nil)!
        client?.urlProtocol(self, didReceive: r, cacheStoragePolicy: .notAllowed)
        client?.urlProtocol(self, didLoad: Data("{}".utf8))
        client?.urlProtocolDidFinishLoading(self)
    }
    override func stopLoading() {}
}

final class TelemetryTests: XCTestCase {
    // 作り物の資料。実の題・URL ではない
    let fakeTitle = "架空の記事: 猫と量子コンピュータ"
    let fakeURL = "https://example.invalid/private/fake-article?token=fake"

    func tempDir() throws -> URL {
        let d = FileManager.default.temporaryDirectory.appendingPathComponent("terrier-telemetry-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: d, withIntermediateDirectories: true)
        addTeardownBlock { try? FileManager.default.removeItem(at: d) }
        return d
    }

    func make(_ dir: URL, level: TelemetryLevel = .info, content: Bool = false, logs: URL? = nil, traces: URL? = nil,
              session: URLSession = .shared, headers: [String: String] = [:]) -> Telemetry {
        Telemetry(config: TelemetryConfig(service: "terrier-app", version: "9.9.9", stateDir: dir, level: level, contentEnabled: content,
                                          logsEndpoint: logs, tracesEndpoint: traces, headers: headers, useOSLog: false, session: session))
    }

    func lines(_ dir: URL) throws -> [[String: Any]] {
        let files = try FileManager.default.contentsOfDirectory(atPath: dir.appendingPathComponent("logs").path)
        XCTAssertEqual(files.count, 1, "\(files)")
        let text = try String(contentsOf: dir.appendingPathComponent("logs").appendingPathComponent(files[0]), encoding: .utf8)
        return try text.split(separator: "\n").map { try JSONSerialization.jsonObject(with: Data($0.utf8)) as! [String: Any] }
    }

    func records(_ req: [String: Any]) -> [[String: Any]] {
        let rl = (req["resourceLogs"] as! [[String: Any]])[0]
        return ((rl["scopeLogs"] as! [[String: Any]])[0])["logRecords"] as! [[String: Any]]
    }

    func attr(_ rec: [String: Any], _ key: String) -> [String: Any]? {
        (rec["attributes"] as? [[String: Any]])?.first { $0["key"] as? String == key }?["value"] as? [String: Any]
    }

    func testFileHasOTLPJSONLines() async throws {
        let dir = try tempDir()
        let t = make(dir)
        await t.withSpan("item.select") { span in
            t.log(.info, "item selected", ["item.id": "01hx2kq8w3e5r7t9y1v3j5m7pa", "item.type": "clip", "count": 3])
            t.log(.debug, "debug is off by default")
            XCTAssertEqual(span.traceID.count, 32)
        }
        t.log(.warn, "outside a span")
        let ls = try lines(dir)
        XCTAssertEqual(ls.count, 2)
        let first = ls[0]
        let res = ((first["resourceLogs"] as! [[String: Any]])[0]["resource"] as! [String: Any])["attributes"] as! [[String: Any]]
        let r = Dictionary(uniqueKeysWithValues: res.map { ($0["key"] as! String, ($0["value"] as! [String: Any])["stringValue"] as! String) })
        XCTAssertEqual(r["service.name"], "terrier-app")
        XCTAssertEqual(r["service.version"], "9.9.9")
        XCTAssertEqual(r["os.type"], "darwin")
        let rec = records(first)[0]
        XCTAssertEqual(rec["severityText"] as? String, "INFO")
        XCTAssertEqual(rec["severityNumber"] as? Int, 9)
        XCTAssertEqual((rec["body"] as? [String: Any])?["stringValue"] as? String, "item selected")
        XCTAssertEqual((rec["traceId"] as? String)?.count, 32)
        XCTAssertEqual((rec["spanId"] as? String)?.count, 16)
        XCTAssertNotEqual(rec["timeUnixNano"] as? String, "0")
        XCTAssertNotNil(rec["observedTimeUnixNano"])
        XCTAssertEqual(attr(rec, "item.id")?["stringValue"] as? String, "01hx2kq8w3e5r7t9y1v3j5m7pa")
        XCTAssertEqual(attr(rec, "count")?["intValue"] as? String, "3")   // 64 ビット整数は文字列
        XCTAssertNil(records(ls[1])[0]["traceId"], "スパンの外の記録に traceId は付かない")
    }

    func testDebugLevelWhenAsked() throws {
        let dir = try tempDir()
        make(dir, level: .debug).log(.debug, "visible")
        XCTAssertEqual(try lines(dir).count, 1)
    }

    struct FakeError: Error, CustomStringConvertible { var description: String { "/Users/fake/架空の記事.md が開けない" } }

    func testDefaultHidesContent() async throws {
        let dir = try tempDir()
        let t = make(dir)
        t.log(.warn, "save failed", ["item.id": "01hx2kq8w3e5r7t9y1v3j5m7pa"],
              content: ["title": fakeTitle, "url": fakeURL, "path": "/Users/fake/x.md"], error: FakeError())
        let raw = try String(contentsOf: dir.appendingPathComponent("logs")
            .appendingPathComponent(FileManager.default.contentsOfDirectory(atPath: dir.appendingPathComponent("logs").path)[0]), encoding: .utf8)
        for secret in [fakeTitle, "猫", "example.invalid", "token=fake", "/Users/fake", "架空の記事.md"] {
            XCTAssertFalse(raw.contains(secret), "ログに \(secret) が出ている")
        }
        let rec = records(try lines(dir)[0])[0]
        XCTAssertEqual(attr(rec, "title.length")?["intValue"] as? String, String(fakeTitle.count))
        XCTAssertNotNil(attr(rec, "url.length"))
        XCTAssertNotNil(attr(rec, "error.type"))
        XCTAssertNil(attr(rec, "error.message"))
        XCTAssertNotNil(attr(rec, "item.id"))
    }

    func testContentOptIn() throws {
        let dir = try tempDir()
        make(dir, content: true).log(.warn, "x", content: ["title": fakeTitle, "url": fakeURL], error: FakeError())
        let rec = records(try lines(dir)[0])[0]
        XCTAssertEqual(attr(rec, "title")?["stringValue"] as? String, fakeTitle)
        XCTAssertEqual(attr(rec, "url")?["stringValue"] as? String, fakeURL)
        XCTAssertNotNil(attr(rec, "error.message"))
        XCTAssertNil(attr(rec, "title.length"))
    }

    func testSendsOTLPJSONToTheEndpoint() async throws {
        FakeCollector.requests = []
        let dir = try tempDir()
        let t = make(dir, logs: URL(string: "http://localhost:4318/v1/logs")!, traces: URL(string: "http://localhost:4318/v1/traces")!,
                     session: FakeCollector.session(), headers: ["X-Fake-Key": "fake"])
        var traceID = ""
        await t.withSpan("root.open", ["root.set": true]) { span in
            traceID = span.traceID
            t.log(.info, "root opened", ["items": 6], content: ["title": fakeTitle])
        }
        await t.flush()
        let reqs = FakeCollector.requests
        let logs = try XCTUnwrap(reqs.first { $0.url.path == "/v1/logs" })
        XCTAssertEqual(logs.headers["Content-Type"], "application/json")
        XCTAssertEqual(logs.headers["X-Fake-Key"], "fake")
        let rec = records(try JSONSerialization.jsonObject(with: logs.body) as! [String: Any])[0]
        XCTAssertEqual((rec["body"] as? [String: Any])?["stringValue"] as? String, "root opened")
        XCTAssertEqual(rec["traceId"] as? String, traceID)
        XCTAssertFalse(String(decoding: logs.body, as: UTF8.self).contains(fakeTitle))

        let tr = try XCTUnwrap(reqs.first { $0.url.path == "/v1/traces" })
        let obj = try JSONSerialization.jsonObject(with: tr.body) as! [String: Any]
        let span = ((((obj["resourceSpans"] as! [[String: Any]])[0]["scopeSpans"] as! [[String: Any]])[0])["spans"] as! [[String: Any]])[0]
        XCTAssertEqual(span["name"] as? String, "root.open")
        XCTAssertEqual(span["traceId"] as? String, traceID)
        XCTAssertEqual((span["spanId"] as? String)?.count, 16)
        // ファイルにも出る
        XCTAssertEqual(try lines(dir).count, 1)
    }

    func testNestedSpansShareTheTrace() async throws {
        let dir = try tempDir()
        let t = make(dir)
        await t.withSpan("outer") { outer in
            await t.withSpan("inner") { inner in
                XCTAssertEqual(inner.traceID, outer.traceID)
                XCTAssertEqual(inner.parentID, outer.spanID)
                XCTAssertNotEqual(inner.spanID, outer.spanID)
            }
        }
    }

    func testDisabledWritesNothing() throws {
        let dir = try tempDir()
        var c = TelemetryConfig(service: "terrier-app", version: "1", stateDir: dir, useOSLog: false)
        c.disabled = true
        Telemetry(config: c).log(.error, "nothing")
        XCTAssertFalse(FileManager.default.fileExists(atPath: dir.appendingPathComponent("logs").path))
    }

    func testEnvironment() {
        let home = URL(fileURLWithPath: "/Users/fake")
        var c = TelemetryConfig.fromEnvironment(version: "1", env: [:], home: home)
        XCTAssertEqual(c.stateDir?.path, "/Users/fake/.local/state/terrier")
        XCTAssertEqual(c.level, .info)
        XCTAssertNil(c.logsEndpoint)
        XCTAssertFalse(c.contentEnabled)
        c = TelemetryConfig.fromEnvironment(version: "1", env: [
            "XDG_STATE_HOME": "/tmp/state", "TERRIER_LOG_LEVEL": "debug", "TERRIER_LOG_CONTENT": "1",
            "OTEL_EXPORTER_OTLP_ENDPOINT": "http://localhost:4318", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://x.invalid/t",
            "OTEL_EXPORTER_OTLP_HEADERS": "a=b, c=d%20e",
        ], home: home)
        XCTAssertEqual(c.stateDir?.path, "/tmp/state/terrier")
        XCTAssertEqual(c.level, .debug)
        XCTAssertTrue(c.contentEnabled)
        XCTAssertEqual(c.logsEndpoint?.absoluteString, "http://localhost:4318/v1/logs")
        XCTAssertEqual(c.tracesEndpoint?.absoluteString, "http://x.invalid/t")
        XCTAssertEqual(c.headers, ["a": "b", "c": "d e"])
        XCTAssertTrue(TelemetryConfig.fromEnvironment(version: "1", env: ["OTEL_SDK_DISABLED": "true"], home: home).disabled)
        // OTEL_LOG_LEVEL は読まない
        XCTAssertEqual(TelemetryConfig.fromEnvironment(version: "1", env: ["OTEL_LOG_LEVEL": "debug"], home: home).level, .info)
    }

    func testDailyFileRotationAndLimits() throws {
        let dir = try tempDir()
        var cal = Calendar(identifier: .gregorian); cal.timeZone = TimeZone(identifier: "Asia/Tokyo")!
        var now = cal.date(from: DateComponents(year: 2026, month: 12, day: 9, hour: 10))!
        for n in ["terrier-app-2026-11-01.jsonl", "terrier-app-2026-11-24.jsonl", "terrier-app-2026-11-25.jsonl", "terrier-app-2026-11-26.jsonl",
                  "terrier-cli-2026-11-01.jsonl", "notes.txt"] {
            try Data("x\n".utf8).write(to: dir.appendingPathComponent(n))
        }
        let f = DailyLogFile(dir: dir, prefix: "terrier-app", now: { now }, maxBytes: 10, timeZone: cal.timeZone)
        try f.write(Data("12345\n".utf8))
        try f.write(Data("67890\n".utf8))      // 上限を超える分は捨てる
        now = cal.date(byAdding: .day, value: 1, to: now)!
        try f.write(Data("next day\n".utf8))
        func read(_ n: String) -> String? { try? String(contentsOf: dir.appendingPathComponent(n), encoding: .utf8) }
        XCTAssertEqual(read("terrier-app-2026-12-09.jsonl"), "12345\n")
        XCTAssertEqual(read("terrier-app-2026-12-10.jsonl"), "next day\n")
        for (n, kept) in [("terrier-app-2026-11-01.jsonl", false), ("terrier-app-2026-11-24.jsonl", false), ("terrier-app-2026-11-25.jsonl", false),
                          ("terrier-app-2026-11-26.jsonl", true), ("terrier-cli-2026-11-01.jsonl", true), ("notes.txt", true)] {
            XCTAssertEqual(read(n) != nil, kept, n)
        }
        let attrs = try FileManager.default.attributesOfItem(atPath: dir.appendingPathComponent("terrier-app-2026-12-09.jsonl").path)
        XCTAssertEqual((attrs[.posixPermissions] as? Int), 0o600)
    }

    func testTwoWritersOnTheSameFileKeepEveryLine() throws {
        let dir = try tempDir()
        let a = DailyLogFile(dir: dir, prefix: "terrier-app")
        let b = DailyLogFile(dir: dir, prefix: "terrier-app")
        for i in 0..<20 {
            try a.write(Data("a\(i)\n".utf8))
            try b.write(Data("b\(i)\n".utf8))
        }
        let name = try FileManager.default.contentsOfDirectory(atPath: dir.path)[0]
        let lines = try String(contentsOf: dir.appendingPathComponent(name), encoding: .utf8).split(separator: "\n")
        XCTAssertEqual(lines.count, 40, "互いの行を上書きしない")
    }
}
