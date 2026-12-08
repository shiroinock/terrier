import Foundation

/// 置き場の決め方。CLI(`terrier`)と同じ順で、既定は置かない
/// (本物の iCloud のフォルダに、うっかり読み書きしないため)。
/// `$TERRIER_ROOT`、設定ファイルの `root`、アプリで選んで覚えた場所の順。
public enum RootResolver {
    public static func resolve(env: [String: String], configFile: URL?, saved: String?) -> URL? {
        if let v = env["TERRIER_ROOT"], !v.isEmpty { return url(v) }
        if let f = configFile, let v = readRoot(f), !v.isEmpty { return url(v) }
        if let v = saved, !v.isEmpty { return url(v) }
        return nil
    }

    /// `$XDG_CONFIG_HOME/terrier/config.toml`(無ければ `~/.config/terrier/config.toml`)
    public static func defaultConfigFile(env: [String: String], home: URL) -> URL {
        let base = env["XDG_CONFIG_HOME"].flatMap { $0.isEmpty ? nil : URL(fileURLWithPath: $0) }
            ?? home.appendingPathComponent(".config")
        return base.appendingPathComponent("terrier/config.toml")
    }

    static func url(_ s: String) -> URL {
        URL(fileURLWithPath: (s as NSString).expandingTildeInPath).standardizedFileURL
    }

    /// `root = "..."` だけを、最初の表(`[`)の前から読む(CLI と同じ)。
    static func readRoot(_ file: URL) -> String? {
        guard let text = try? String(contentsOf: file, encoding: .utf8) else { return nil }
        for raw in text.split(separator: "\n", omittingEmptySubsequences: false) {
            let line = raw.trimmingCharacters(in: .whitespaces)
            if line.hasPrefix("#") { continue }
            if line.hasPrefix("[") { break }
            guard let eq = line.firstIndex(of: "=") else { continue }
            guard line[..<eq].trimmingCharacters(in: .whitespaces) == "root" else { continue }
            var v = line[line.index(after: eq)...].trimmingCharacters(in: .whitespaces)
            if let q = v.first, q == "\"" || q == "'" {
                v.removeFirst()
                guard let end = v.firstIndex(of: q) else { return nil }
                return String(v[..<end])
            }
            if let hash = v.firstIndex(of: "#") { v = String(v[..<hash]).trimmingCharacters(in: .whitespaces) }
            return v
        }
        return nil
    }
}
