import Foundation

// OTLP/JSON(https://opentelemetry.io/docs/specs/otlp/#json-protobuf-encoding)の形。
// フィールド名は lowerCamelCase、64 ビット整数は文字列、ID は 16 進。
// OpenTelemetry の Swift SDK は入れず、必要な分だけをここで持つ。

enum OTLP {
    struct AnyValue: Codable, Equatable {
        var stringValue: String?
        var boolValue: Bool?
        var intValue: String?
        var doubleValue: Double?

        init(_ v: TelemetryValue) {
            switch v {
            case .string(let s): stringValue = s
            case .bool(let b): boolValue = b
            case .int(let i): intValue = String(i)
            case .double(let d): doubleValue = d
            }
        }

        init(string: String) { stringValue = string }
    }

    struct KeyValue: Codable, Equatable {
        var key: String
        var value: AnyValue
    }

    struct Resource: Codable, Equatable {
        var attributes: [KeyValue]
    }

    struct Scope: Codable, Equatable {
        var name: String
        var version: String?
    }

    struct LogRecord: Codable, Equatable {
        var timeUnixNano: String
        var observedTimeUnixNano: String
        var severityNumber: Int
        var severityText: String
        var body: AnyValue
        var attributes: [KeyValue]
        var traceId: String?
        var spanId: String?
        var flags: Int?
    }

    struct ScopeLogs: Codable { var scope: Scope; var logRecords: [LogRecord] }
    struct ResourceLogs: Codable { var resource: Resource; var scopeLogs: [ScopeLogs] }
    struct LogsRequest: Codable { var resourceLogs: [ResourceLogs] }

    struct Status: Codable, Equatable {
        var code: Int      // 0 unset, 1 ok, 2 error
        var message: String?
    }

    struct Span: Codable, Equatable {
        var traceId: String
        var spanId: String
        var parentSpanId: String?
        var name: String
        var kind: Int      // 1 = internal
        var startTimeUnixNano: String
        var endTimeUnixNano: String
        var attributes: [KeyValue]
        var status: Status
    }

    struct ScopeSpans: Codable { var scope: Scope; var spans: [Span] }
    struct ResourceSpans: Codable { var resource: Resource; var scopeSpans: [ScopeSpans] }
    struct TracesRequest: Codable { var resourceSpans: [ResourceSpans] }

    static func nanos(_ d: Date) -> String {
        String(UInt64(max(0, d.timeIntervalSince1970) * 1_000_000_000))
    }

    static func keyValues(_ attrs: [String: TelemetryValue]) -> [KeyValue] {
        attrs.keys.sorted().map { KeyValue(key: $0, value: AnyValue(attrs[$0]!)) }
    }

    static func encoder() -> JSONEncoder {
        let e = JSONEncoder()
        e.outputFormatting = [.withoutEscapingSlashes]
        return e
    }
}

/// ログの値。
public enum TelemetryValue: Equatable, Sendable, ExpressibleByStringLiteral, ExpressibleByIntegerLiteral, ExpressibleByBooleanLiteral, ExpressibleByFloatLiteral {
    case string(String)
    case int(Int)
    case bool(Bool)
    case double(Double)

    public init(stringLiteral value: String) { self = .string(value) }
    public init(integerLiteral value: Int) { self = .int(value) }
    public init(booleanLiteral value: Bool) { self = .bool(value) }
    public init(floatLiteral value: Double) { self = .double(value) }

    var text: String {
        switch self {
        case .string(let s): return s
        case .int(let i): return String(i)
        case .bool(let b): return b ? "true" : "false"
        case .double(let d): return String(d)
        }
    }
}

public typealias TelemetryAttributes = [String: TelemetryValue]
