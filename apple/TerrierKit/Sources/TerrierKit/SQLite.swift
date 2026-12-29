import Foundation
import SQLite3

public enum SQLiteError: Error, CustomStringConvertible {
    case open(String)
    case prepare(String)
    case step(String)

    public var description: String {
        switch self {
        case .open(let m): return "SQLite を開けない: \(m)"
        case .prepare(let m): return "SQL が通らない: \(m)"
        case .step(let m): return "SQL の実行に失敗: \(m)"
        }
    }
}

/// OS の SQLite の読み出し専用の薄い包み。索引(library.sqlite)を読むためだけに使う。
public final class SQLiteDB {
    public enum Bind {
        case text(String)
        case int(Int)
    }

    public struct Row {
        fileprivate let stmt: OpaquePointer

        public func text(_ i: Int32) -> String? {
            guard sqlite3_column_type(stmt, i) != SQLITE_NULL, let c = sqlite3_column_text(stmt, i) else { return nil }
            return String(cString: c)
        }

        public func int(_ i: Int32) -> Int? {
            guard sqlite3_column_type(stmt, i) != SQLITE_NULL else { return nil }
            return Int(sqlite3_column_int64(stmt, i))
        }
    }

    private var db: OpaquePointer?
    private static let transient = unsafeBitCast(-1, to: sqlite3_destructor_type.self)

    public init(path: String) throws {
        var handle: OpaquePointer?
        // FULLMUTEX: 1 つの接続を、画面と裏の仕事の両方から使う(OS の SQLite は、指定しないと同時に使えない)
        let rc = sqlite3_open_v2(path, &handle, SQLITE_OPEN_READONLY | SQLITE_OPEN_FULLMUTEX, nil)
        if rc != SQLITE_OK {
            let msg = handle.map { String(cString: sqlite3_errmsg($0)) } ?? "code \(rc)"
            sqlite3_close(handle)
            throw SQLiteError.open(msg)
        }
        db = handle
    }

    deinit { sqlite3_close(db) }

    public func query<T>(_ sql: String, _ binds: [Bind] = [], _ map: (Row) -> T) throws -> [T] {
        var stmt: OpaquePointer?
        guard sqlite3_prepare_v2(db, sql, -1, &stmt, nil) == SQLITE_OK, let s = stmt else {
            throw SQLiteError.prepare(String(cString: sqlite3_errmsg(db)))
        }
        defer { sqlite3_finalize(s) }
        for (i, b) in binds.enumerated() {
            let idx = Int32(i + 1)
            switch b {
            case .text(let v): sqlite3_bind_text(s, idx, v, -1, Self.transient)
            case .int(let v): sqlite3_bind_int64(s, idx, Int64(v))
            }
        }
        var out: [T] = []
        while true {
            let rc = sqlite3_step(s)
            if rc == SQLITE_ROW {
                out.append(map(Row(stmt: s)))
            } else if rc == SQLITE_DONE {
                return out
            } else {
                throw SQLiteError.step(String(cString: sqlite3_errmsg(db)))
            }
        }
    }
}
