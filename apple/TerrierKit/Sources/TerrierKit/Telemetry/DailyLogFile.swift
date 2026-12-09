import Foundation

/// `<dir>/<prefix>-YYYY-MM-DD.jsonl`(手元の日付)に 1 行ずつ足す。ファイルは 0600、ディレクトリは 0700。
/// 同じ prefix の古いファイル(`keepDays` 日より前)は、日が変わるときと開くときに消す。
/// 1 日のファイルが `maxBytes` に届いたら、その日の残りの記録は捨てる。
final class DailyLogFile {
    static let keepDays = 14
    static let maxBytes = 8 << 20

    private let dir: URL
    private let prefix: String
    private let now: () -> Date
    private let maxBytes: Int
    private let keepDays: Int
    private var handle: FileHandle?
    private var day = ""
    private var size = 0
    private let formatter: DateFormatter

    init(dir: URL, prefix: String, now: @escaping () -> Date = Date.init,
         maxBytes: Int = DailyLogFile.maxBytes, keepDays: Int = DailyLogFile.keepDays, timeZone: TimeZone = .current) {
        self.dir = dir; self.prefix = prefix; self.now = now; self.maxBytes = maxBytes; self.keepDays = keepDays
        formatter = DateFormatter()
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.calendar = Calendar(identifier: .gregorian)
        formatter.timeZone = timeZone
        formatter.dateFormat = "yyyy-MM-dd"
    }

    deinit { try? handle?.close() }

    func write(_ line: Data) throws {
        let today = formatter.string(from: now())
        if handle == nil || today != day { try open(today) }
        if size + line.count > maxBytes { return }
        try handle?.write(contentsOf: line)
        size += line.count
    }

    private func open(_ today: String) throws {
        try? handle?.close()
        handle = nil
        let fm = FileManager.default
        try fm.createDirectory(at: dir, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        let url = dir.appendingPathComponent("\(prefix)-\(today).jsonl")
        // O_APPEND: 同じファイルに書くプロセスが 2 つあっても、行が互いを上書きしない
        let fd = Darwin.open(url.path, O_WRONLY | O_APPEND | O_CREAT, 0o600)
        guard fd >= 0 else { throw CocoaError(.fileWriteUnknown) }
        let h = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
        var st = stat()
        size = fstat(fd, &st) == 0 ? Int(st.st_size) : 0
        handle = h
        day = today
        prune(today: today)
    }

    private func prune(today: String) {
        guard let t = formatter.date(from: today),
              let cutoff = Calendar(identifier: .gregorian).date(byAdding: .day, value: -keepDays, to: t) else { return }
        let oldest = formatter.string(from: cutoff)
        guard let names = try? FileManager.default.contentsOfDirectory(atPath: dir.path) else { return }
        let head = prefix + "-", tail = ".jsonl"
        for n in names where n.hasPrefix(head) && n.hasSuffix(tail) {
            let stamp = String(n.dropFirst(head.count).dropLast(tail.count))
            guard stamp.count == 10, formatter.date(from: stamp) != nil else { continue }   // 自分のファイルだけ
            if stamp < oldest { try? FileManager.default.removeItem(at: dir.appendingPathComponent(n)) }
        }
    }
}
