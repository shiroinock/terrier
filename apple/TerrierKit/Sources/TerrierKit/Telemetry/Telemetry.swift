import Foundation
import os

public enum TelemetryLevel: Int, Comparable, Sendable {
    case debug = 5, info = 9, warn = 13, error = 17    // OTLP の SeverityNumber

    public static func < (a: TelemetryLevel, b: TelemetryLevel) -> Bool { a.rawValue < b.rawValue }

    var text: String {
        switch self {
        case .debug: return "DEBUG"
        case .info: return "INFO"
        case .warn: return "WARN"
        case .error: return "ERROR"
        }
    }

    var osLevel: OSLogType {
        switch self {
        case .debug: return .debug
        case .info: return .info
        case .warn: return .default
        case .error: return .error
        }
    }
}

/// 設定。環境変数から作る(`fromEnvironment`)。
public struct TelemetryConfig {
    public var service: String
    public var version: String
    /// ログのファイルの置き場所 `<stateDir>/logs`。nil ならファイルに書かない
    public var stateDir: URL?
    public var level: TelemetryLevel
    /// `TERRIER_LOG_CONTENT=1`: 題・URL・本文・パス・エラーの文を出す(デバッグのときだけ)
    public var contentEnabled: Bool
    public var logsEndpoint: URL?
    public var tracesEndpoint: URL?
    public var headers: [String: String]
    public var disabled: Bool
    public var useOSLog: Bool
    public var session: URLSession
    public var now: () -> Date

    public init(service: String, version: String, stateDir: URL?, level: TelemetryLevel = .info, contentEnabled: Bool = false,
                logsEndpoint: URL? = nil, tracesEndpoint: URL? = nil, headers: [String: String] = [:], disabled: Bool = false,
                useOSLog: Bool = true, session: URLSession = .shared, now: @escaping () -> Date = Date.init) {
        self.service = service; self.version = version; self.stateDir = stateDir; self.level = level
        self.contentEnabled = contentEnabled; self.logsEndpoint = logsEndpoint; self.tracesEndpoint = tracesEndpoint
        self.headers = headers; self.disabled = disabled; self.useOSLog = useOSLog; self.session = session; self.now = now
    }

    /// `$XDG_STATE_HOME/terrier`(無ければ `~/.local/state/terrier`)。CLI と同じ
    public static func stateDir(env: [String: String], home: URL) -> URL {
        if let v = env["XDG_STATE_HOME"], v.hasPrefix("/") { return URL(fileURLWithPath: v).appendingPathComponent("terrier") }
        return home.appendingPathComponent(".local/state/terrier")
    }

    /// 重さは `TERRIER_LOG_LEVEL`(debug・info・warn・error。既定 info)。
    /// `OTEL_LOG_LEVEL` は読まない(OpenTelemetry では SDK 自身の診断の重さで、アプリの記録の重さではない)。
    /// 送り先は `OTEL_EXPORTER_OTLP_ENDPOINT`(と `_LOGS_`・`_TRACES_` の形、`_HEADERS`)。
    /// アプリは OTLP/HTTP の JSON だけを送る(`OTEL_EXPORTER_OTLP_PROTOCOL` は見ない)。
    public static func fromEnvironment(service: String = "terrier-app", version: String, env: [String: String], home: URL,
                                       session: URLSession = .shared) -> TelemetryConfig {
        func nonEmpty(_ k: String) -> String? { env[k].flatMap { $0.trimmingCharacters(in: .whitespaces).isEmpty ? nil : $0 } }
        func endpoint(_ specific: String, path: String) -> URL? {
            if let v = nonEmpty(specific) { return URL(string: v) }
            guard var base = nonEmpty("OTEL_EXPORTER_OTLP_ENDPOINT") else { return nil }
            if !base.hasSuffix("/") { base += "/" }
            return URL(string: base + path)
        }
        var headers: [String: String] = [:]
        for pair in (nonEmpty("OTEL_EXPORTER_OTLP_HEADERS") ?? "").split(separator: ",") {
            let kv = pair.split(separator: "=", maxSplits: 1).map { $0.trimmingCharacters(in: .whitespaces) }
            if kv.count == 2, !kv[0].isEmpty { headers[kv[0]] = kv[1].removingPercentEncoding ?? kv[1] }
        }
        let level: TelemetryLevel
        switch (env["TERRIER_LOG_LEVEL"] ?? "").lowercased() {
        case "debug": level = .debug
        case "warn", "warning": level = .warn
        case "error": level = .error
        default: level = .info
        }
        return TelemetryConfig(
            service: service, version: version, stateDir: stateDir(env: env, home: home), level: level,
            contentEnabled: env["TERRIER_LOG_CONTENT"] == "1",
            logsEndpoint: endpoint("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", path: "v1/logs"),
            tracesEndpoint: endpoint("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", path: "v1/traces"),
            headers: headers, disabled: (env["OTEL_SDK_DISABLED"] ?? "").lowercased() == "true", session: session)
    }
}

/// 1 回の操作(置き場を開く・選ぶ・保存するなど)のスパン。同じ `traceId` で、その間のログをつなぐ。
public final class TelemetrySpan: @unchecked Sendable {
    public let name: String
    public let traceID: String
    public let spanID: String
    let parentID: String?
    let start: Date
    private let lock = NSLock()
    private var attributes: TelemetryAttributes
    private var ended = false
    weak var telemetry: Telemetry?

    init(name: String, traceID: String, spanID: String, parentID: String?, start: Date, attributes: TelemetryAttributes, telemetry: Telemetry) {
        self.name = name; self.traceID = traceID; self.spanID = spanID; self.parentID = parentID
        self.start = start; self.attributes = attributes; self.telemetry = telemetry
    }

    public func setAttribute(_ key: String, _ value: TelemetryValue) {
        lock.lock(); attributes[key] = value; lock.unlock()
    }

    /// スパンを閉じて送る。`error` があればエラーの印を付ける(エラーの文は `contentEnabled` のときだけ)。
    public func end(error: Error? = nil) {
        lock.lock()
        if ended { lock.unlock(); return }
        ended = true
        let attrs = attributes
        lock.unlock()
        telemetry?.finish(self, attributes: attrs, error: error)
    }

    /// 閉じずに捨てる(何も起きなかった操作)
    public func discard() {
        lock.lock(); ended = true; lock.unlock()
    }
}

/// アプリのログ・トレース。OTLP の JSON を `$XDG_STATE_HOME/terrier/logs/terrier-app-YYYY-MM-DD.jsonl` に 1 行 1 件で書き、
/// `os.Logger`(subsystem `dev.shiroinock.terrier`)にも同じ内容を出す。送り先の環境変数があれば OTLP/HTTP の JSON でも送る。
/// 既定では題・URL・本文・パスを出さない(`content:` と `error:` で渡したものは `contentEnabled` のときだけ)。
public final class Telemetry: @unchecked Sendable {
    public static let subsystem = "dev.shiroinock.terrier"
    @TaskLocal public static var currentSpan: TelemetrySpan?

    private static let sharedLock = NSLock()
    nonisolated(unsafe) private static var _shared: Telemetry?
    /// アプリが `bootstrap` したもの。それまでは何もしない。
    public static var shared: Telemetry {
        sharedLock.lock(); defer { sharedLock.unlock() }
        return _shared ?? Telemetry(config: TelemetryConfig(service: "terrier-app", version: "", stateDir: nil, disabled: true))
    }
    public static func bootstrap(_ t: Telemetry) {
        sharedLock.lock(); _shared = t; sharedLock.unlock()
    }

    public let config: TelemetryConfig
    private let resource: OTLP.Resource
    private let scope: OTLP.Scope
    private let file: DailyLogFile?
    private let osLog: Logger
    private let lock = NSLock()
    private var pendingLogs: [OTLP.LogRecord] = []
    private var pendingSpans: [OTLP.Span] = []
    private var flushScheduled = false
    private var fileFailed = false
    /// 送信中のバッチ(終了のとき、これも待つ)
    private let inflight = DispatchGroup()

    public init(config: TelemetryConfig) {
        self.config = config
        resource = OTLP.Resource(attributes: [
            .init(key: "os.type", value: .init(string: "darwin")),
            .init(key: "service.name", value: .init(string: config.service)),
            .init(key: "service.version", value: .init(string: config.version)),
        ])
        scope = OTLP.Scope(name: "dev.shiroinock.terrier/app", version: config.version)
        if let dir = config.stateDir, !config.disabled {
            file = DailyLogFile(dir: dir.appendingPathComponent("logs"), prefix: config.service, now: config.now)
        } else {
            file = nil
        }
        osLog = Logger(subsystem: Telemetry.subsystem, category: config.service)
    }

    // MARK: ログ

    /// 1 件のログ。`attrs` には ID・種類・件数・長さだけを入れる。題・URL・本文・パスは `content:` に渡す
    /// (`contentEnabled` でなければ、中身の代わりに `<key>.length` が出る)。
    public func log(_ level: TelemetryLevel, _ body: String, _ attrs: TelemetryAttributes = [:], content: [String: String] = [:],
                    error: Error? = nil, span: TelemetrySpan? = nil) {
        guard !config.disabled, level >= config.level else { return }
        let span = span ?? Telemetry.currentSpan
        let all = sanitized(attrs, content: content, error: error)
        let t = config.now()
        let rec = OTLP.LogRecord(
            timeUnixNano: OTLP.nanos(t), observedTimeUnixNano: OTLP.nanos(t),
            severityNumber: level.rawValue, severityText: level.text, body: .init(string: body),
            attributes: OTLP.keyValues(all), traceId: span?.traceID, spanId: span?.spanID, flags: span == nil ? nil : 1)
        write(rec)
        if config.useOSLog {
            let line = body + all.keys.sorted().map { " \($0)=\(all[$0]!.text)" }.joined()
            osLog.log(level: level.osLevel, "\(line, privacy: .public)")
        }
        enqueue(log: rec)
    }

    private func sanitized(_ attrs: TelemetryAttributes, content: [String: String], error: Error?) -> TelemetryAttributes {
        var all = attrs
        for (k, v) in content {
            if config.contentEnabled { all[k] = .string(v) } else { all[k + ".length"] = .int(v.count) }
        }
        if let error {
            all["error.type"] = .string(String(reflecting: type(of: error)))
            if config.contentEnabled { all["error.message"] = .string("\(error)") }
        }
        return all
    }

    private func write(_ rec: OTLP.LogRecord) {
        guard let file else { return }
        let req = OTLP.LogsRequest(resourceLogs: [.init(resource: resource, scopeLogs: [.init(scope: scope, logRecords: [rec])])])
        guard var line = try? OTLP.encoder().encode(req) else { return }
        line.append(0x0a)
        lock.lock(); defer { lock.unlock() }
        do { try file.write(line) } catch {
            if !fileFailed {   // 書けなくても操作は止めない。1 回だけ os.Logger に出す
                fileFailed = true
                osLog.error("ログのファイルに書けない: \(String(reflecting: type(of: error)), privacy: .public)")
            }
        }
    }

    // MARK: スパン

    public func startSpan(_ name: String, _ attrs: TelemetryAttributes = [:]) -> TelemetrySpan {
        let parent = Telemetry.currentSpan
        return TelemetrySpan(name: name, traceID: parent?.traceID ?? Telemetry.randomHex(16), spanID: Telemetry.randomHex(8),
                             parentID: parent?.spanID, start: config.now(), attributes: attrs, telemetry: self)
    }

    /// `body` の間、ログが同じスパン(トレース)につながる。
    public func withSpan<T>(_ name: String, _ attrs: TelemetryAttributes = [:], _ body: (TelemetrySpan) async throws -> T) async rethrows -> T {
        let span = startSpan(name, attrs)
        do {
            let v = try await Telemetry.$currentSpan.withValue(span) { try await body(span) }
            span.end()
            return v
        } catch {
            span.end(error: error)
            throw error
        }
    }

    func finish(_ span: TelemetrySpan, attributes: TelemetryAttributes, error: Error?) {
        guard !config.disabled else { return }
        var attrs = attributes
        if let error {
            attrs["error.type"] = .string(String(reflecting: type(of: error)))
            if config.contentEnabled { attrs["error.message"] = .string("\(error)") }
        }
        let rec = OTLP.Span(traceId: span.traceID, spanId: span.spanID, parentSpanId: span.parentID, name: span.name, kind: 1,
                            startTimeUnixNano: OTLP.nanos(span.start), endTimeUnixNano: OTLP.nanos(config.now()),
                            attributes: OTLP.keyValues(attrs), status: .init(code: error == nil ? 0 : 2, message: error == nil ? nil : "failed"))
        enqueue(span: rec)
    }

    static func randomHex(_ bytes: Int) -> String {
        var g = SystemRandomNumberGenerator()
        while true {
            let s = (0..<bytes).map { _ in String(format: "%02x", UInt8.random(in: 0...255, using: &g)) }.joined()
            if s.contains(where: { $0 != "0" }) { return s }   // 全部 0 の ID は無効
        }
    }

    // MARK: OTLP/HTTP の送り(JSON)

    private func enqueue(log rec: OTLP.LogRecord? = nil, span: OTLP.Span? = nil) {
        guard config.logsEndpoint != nil || config.tracesEndpoint != nil else { return }
        lock.lock()
        if let rec, config.logsEndpoint != nil { pendingLogs.append(rec) }
        if let span, config.tracesEndpoint != nil { pendingSpans.append(span) }
        let kick = !flushScheduled
        flushScheduled = true
        lock.unlock()
        if kick {
            DispatchQueue.global().asyncAfter(deadline: .now() + 1) { [self] in Task { await flush() } }
        }
    }

    private func takePending() -> ([OTLP.LogRecord], [OTLP.Span]) {
        lock.withLock {
            defer { pendingLogs = []; pendingSpans = []; flushScheduled = false }
            return (pendingLogs, pendingSpans)
        }
    }

    /// たまっている分を送る。送れなかった分は捨てる(再送しない)。
    public func flush() async {
        inflight.enter()
        defer { inflight.leave() }
        let (logs, spans) = takePending()
        if let url = config.logsEndpoint, !logs.isEmpty {
            let req = OTLP.LogsRequest(resourceLogs: [.init(resource: resource, scopeLogs: [.init(scope: scope, logRecords: logs)])])
            await post(req, to: url)
        }
        if let url = config.tracesEndpoint, !spans.isEmpty {
            let req = OTLP.TracesRequest(resourceSpans: [.init(resource: resource, scopeSpans: [.init(scope: scope, spans: spans)])])
            await post(req, to: url)
        }
    }

    /// 終了のときに、短い間だけ待って送る。
    public func flushBlocking(timeout: TimeInterval = 2) {
        let sem = DispatchSemaphore(value: 0)
        Task.detached { [self] in await flush(); sem.signal() }
        let deadline = DispatchTime.now() + timeout
        _ = sem.wait(timeout: deadline)
        _ = inflight.wait(timeout: deadline)   // 先に始まっていた送りも待つ
    }

    private func post<T: Encodable>(_ body: T, to url: URL) async {
        guard let data = try? OTLP.encoder().encode(body) else { return }
        var req = URLRequest(url: url, timeoutInterval: 5)
        req.httpMethod = "POST"
        req.httpBody = data
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        for (k, v) in config.headers { req.setValue(v, forHTTPHeaderField: k) }
        do { _ = try await config.session.data(for: req) } catch {
            osLog.debug("OTLP の送り先に届かない: \(String(reflecting: type(of: error)), privacy: .public)")
        }
    }
}
