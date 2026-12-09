import Foundation
import XCTest
import TerrierKit
@testable import Terrier

/// 偽の送り先(OTLP/HTTP)。URLSession に差して、届いたリクエストを溜める
final class FakeOTLPServer: URLProtocol {
    nonisolated(unsafe) static var bodies: [String: Data] = [:]   // パス → 本文
    static let lock = NSLock()

    static func session() -> URLSession {
        let c = URLSessionConfiguration.ephemeral
        c.protocolClasses = [FakeOTLPServer.self]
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
        FakeOTLPServer.lock.lock(); FakeOTLPServer.bodies[request.url!.path, default: Data()].append(body); FakeOTLPServer.lock.unlock()
        client?.urlProtocol(self, didReceive: HTTPURLResponse(url: request.url!, statusCode: 200, httpVersion: nil, headerFields: nil)!,
                            cacheStoragePolicy: .notAllowed)
        client?.urlProtocol(self, didLoad: Data("{}".utf8))
        client?.urlProtocolDidFinishLoading(self)
    }
    override func stopLoading() {}
}

/// アプリの操作(置き場を開く・選ぶ・保存する)が、OTLP の JSON をファイルに書き、送り先があれば送る。
/// 既定の設定では、作り物の資料の題・URL がログに出ない。
@MainActor
final class TelemetryAppTests: XCTestCase {
    override func tearDown() async throws {
        Telemetry.bootstrap(Telemetry(config: TelemetryConfig(service: "terrier-app", version: "", stateDir: nil, disabled: true)))
    }

    func tempDir() throws -> URL {
        let tmp = FileManager.default.temporaryDirectory.appendingPathComponent("terrier-app-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: tmp, withIntermediateDirectories: true)
        addTeardownBlock { try? FileManager.default.removeItem(at: tmp) }
        return tmp
    }

    func fixture(into tmp: URL) throws -> URL {
        let src = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent().deletingLastPathComponent()
            .appendingPathComponent("TerrierKit/Tests/TerrierKitTests/Fixtures/library")
        let dst = tmp.appendingPathComponent("library")
        try FileManager.default.copyItem(at: src, to: dst)
        return dst
    }

    func makeModel(root: URL, tmp: URL) -> LibraryModel {
        LibraryModel(cacheDir: tmp.appendingPathComponent("cache"), defaults: UserDefaults(suiteName: "terrier-test-\(UUID().uuidString)")!,
                     env: ["TERRIER_ROOT": root.path], configFile: nil)
    }

    func logText(_ state: URL) throws -> String {
        let dir = state.appendingPathComponent("logs")
        let files = try FileManager.default.contentsOfDirectory(atPath: dir.path).filter { $0.hasPrefix("terrier-app-") && $0.hasSuffix(".jsonl") }
        XCTAssertEqual(files.count, 1)
        return try String(contentsOf: dir.appendingPathComponent(files[0]), encoding: .utf8)
    }

    func testOperationsWriteOTLPJSONWithoutContent() async throws {
        let tmp = try tempDir()
        let state = tmp.appendingPathComponent("state")
        let root = try fixture(into: tmp)
        Telemetry.bootstrap(Telemetry(config: .init(service: "terrier-app", version: "1.0", stateDir: state, level: .debug, useOSLog: false)))
        let m = makeModel(root: root, tmp: tmp)
        await m.choose(root: root)
        m.filter = .all
        XCTAssertFalse(m.items.isEmpty)
        let target = try XCTUnwrap(m.items.first { $0.title.hasPrefix("Transformer") })
        m.select(target.id)
        await m.editor.select(root: root, item: m.selectedItem)
        m.editor.beginEdit()
        m.editor.draft?.title = "架空の直した題"
        await m.mutate { await m.editor.save(root: m.root) }

        let text = try logText(state)
        let lines = try text.split(separator: "\n").map { try JSONSerialization.jsonObject(with: Data($0.utf8)) as! [String: Any] }
        XCTAssertGreaterThanOrEqual(lines.count, 4)
        // どの行も OTLP の ExportLogsServiceRequest
        for l in lines { XCTAssertNotNil(l["resourceLogs"]) }
        for want in ["root opened", "index loaded", "selection changed", "item saved"] {
            XCTAssertTrue(text.contains(want), "\(want) が無い")
        }
        XCTAssertTrue(text.contains(target.id), "資料の ID は出る")
        // 題・URL・パスは出ない
        for secret in m.items.map(\.title) + m.items.compactMap(\.url) + ["架空の直した題", root.path, "unknown_field"] {
            XCTAssertFalse(secret.isEmpty || text.contains(secret), "ログに \(secret) が出ている")
        }
        // 置き場を開く操作は 1 つのトレースにつながる
        let opened = try XCTUnwrap(text.split(separator: "\n").first { $0.contains("root opened") })
        let tid = try XCTUnwrap(opened.range(of: "\"traceId\":\"").map { String(opened[$0.upperBound...].prefix(32)) })
        XCTAssertEqual(tid.count, 32)
        XCTAssertTrue(text.split(separator: "\n").filter { $0.contains(tid) }.count >= 3, "root.open の記録が同じ traceId でつながる")
    }

    func testOperationsAreSentToTheEndpoint() async throws {
        FakeOTLPServer.bodies = [:]
        let tmp = try tempDir()
        let root = try fixture(into: tmp)
        let cfg = TelemetryConfig.fromEnvironment(version: "1.0", env: ["OTEL_EXPORTER_OTLP_ENDPOINT": "http://localhost:4318", "XDG_STATE_HOME": tmp.path],
                                                  home: tmp, session: FakeOTLPServer.session())
        let tel = Telemetry(config: cfg)
        Telemetry.bootstrap(tel)
        let m = makeModel(root: root, tmp: tmp)
        await m.choose(root: root)
        await tel.flush()
        let logs = String(decoding: FakeOTLPServer.bodies["/v1/logs"] ?? Data(), as: UTF8.self)
        XCTAssertTrue(logs.contains("\"service.name\""))
        XCTAssertTrue(logs.contains("terrier-app"))
        XCTAssertTrue(logs.contains("root opened"))
        let traces = String(decoding: FakeOTLPServer.bodies["/v1/traces"] ?? Data(), as: UTF8.self)
        XCTAssertTrue(traces.contains("\"root.open\""))
        XCTAssertTrue(FileManager.default.fileExists(atPath: tmp.appendingPathComponent("terrier/logs").path), "ファイルにも書く")
    }
}
