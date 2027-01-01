import Foundation

/// index/manifest.json(CLI が最後に書く)。
public struct Manifest: Decodable, Equatable, Sendable {
    public struct FileInfo: Decodable, Equatable, Sendable {
        public var sha256: String
        public var bytes: Int
    }

    /// `terrier ingest` の直近の結果。
    public struct Ingest: Decodable, Equatable, Sendable {
        public var lastRun: String?
        public var created: Int?
        public var merged: Int?
        public var inboxFailed: Int?
        public var captured: Int?
        public var captureFailedThisRun: Int?
        public var captureFailedTotal: Int?

        enum CodingKeys: String, CodingKey {
            case lastRun = "last_run", created, merged
            case inboxFailed = "inbox_failed", captured
            case captureFailedThisRun = "capture_failed_this_run"
            case captureFailedTotal = "capture_failed_total"
        }
    }

    public struct XSync: Decodable, Equatable, Sendable {
        public var connected: Bool
        public var lastSuccess: String?
        public var consecutiveFailures: Int?
        public var lastFailure: String?
        public var lastFailureAt: String?
        public var lastError: String?
        public var lastErrorAt: String?

        enum CodingKeys: String, CodingKey {
            case connected, lastSuccess = "last_success", consecutiveFailures = "consecutive_failures"
            case lastFailure = "last_failure", lastFailureAt = "last_failure_at"
            case lastError = "last_error", lastErrorAt = "last_error_at"
        }
    }

    public var version: Int
    public var generation: Int
    public var builtAt: String
    public var counts: [String: Int]
    public var files: [String: FileInfo]
    public var ingest: Ingest?
    public var x: XSync?

    enum CodingKeys: String, CodingKey {
        case version, generation, counts, files, ingest, x
        case builtAt = "built_at"
    }

    public static func read(from url: URL) throws -> Manifest {
        try JSONDecoder().decode(Manifest.self, from: Data(contentsOf: url))
    }
}
