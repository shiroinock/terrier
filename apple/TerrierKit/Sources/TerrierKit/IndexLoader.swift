import CryptoKit
import Foundation

public enum IndexError: Error, CustomStringConvertible {
    case noManifest
    case notReady(String)

    public var description: String {
        switch self {
        case .noManifest: return "索引がまだ無い(index/manifest.json が読めない)。Mac で terrier index build を流す"
        case .notReady(let m): return "索引が同期の途中: \(m)"
        }
    }
}

/// 開いた索引と、その中身を指す sha256(manifest の値)。
public struct LoadedIndex: Sendable {
    public let index: LibraryIndex
    public let sha256: String
}

/// 索引を安全に開く。manifest の sha256 と合うまで新しい索引は使わない(途中まで同期された DB を開かない)。
/// 開くのは置き場の外に写したもの(iCloud の上の SQLite を直接開かない)。
public enum IndexLoader {
    public static func load(root: URL, cacheDir: URL) throws -> LibraryIndex {
        try loadWithSum(root: root, cacheDir: cacheDir).index
    }

    /// - Parameter manifest: すでに読んだ manifest(渡せば読み直さない。読んだ時点と開く時点のずれを防ぐ)
    public static func loadWithSum(root: URL, cacheDir: URL, manifest known: Manifest? = nil) throws -> LoadedIndex {
        let dir = root.appendingPathComponent("index")
        guard let manifest = known ?? (try? Manifest.read(from: dir.appendingPathComponent("manifest.json"))) else {
            throw IndexError.noManifest
        }
        guard let info = manifest.files["library.sqlite"] else {
            throw IndexError.notReady("manifest に library.sqlite が無い")
        }
        let src = dir.appendingPathComponent("library.sqlite")
        let dst = cacheDir.appendingPathComponent("library-\(manifest.generation)-\(info.sha256.prefix(12)).sqlite")
        let fm = FileManager.default
        try fm.createDirectory(at: cacheDir, withIntermediateDirectories: true)
        if !fm.fileExists(atPath: dst.path) {
            // 全部読む前に、大きさで同期の途中かを見分ける(落ちていない・途中まで)
            let size = (try? fm.attributesOfItem(atPath: src.path)[.size] as? Int) ?? nil
            guard size == info.bytes else {
                throw IndexError.notReady("library.sqlite がまだ揃っていない(\(size.map(String.init) ?? "無し") / \(info.bytes) バイト)")
            }
            guard let data = try? Data(contentsOf: src, options: .mappedIfSafe) else {
                throw IndexError.notReady("library.sqlite がまだ落ちていない")
            }
            let sum = SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined()
            guard sum == info.sha256 else {
                throw IndexError.notReady("library.sqlite の sha256 が manifest と合わない")
            }
            let tmp = dst.appendingPathExtension("tmp")
            try? fm.removeItem(at: tmp)
            try data.write(to: tmp)
            try fm.moveItem(at: tmp, to: dst)
        }
        pruneOld(cacheDir: cacheDir, keep: dst)
        return LoadedIndex(index: try LibraryIndex(path: dst.path, manifest: manifest), sha256: info.sha256)
    }

    static func pruneOld(cacheDir: URL, keep: URL) {
        let fm = FileManager.default
        guard let names = try? fm.contentsOfDirectory(atPath: cacheDir.path) else { return }
        for n in names where n.hasPrefix("library-") && n != keep.lastPathComponent {
            try? fm.removeItem(at: cacheDir.appendingPathComponent(n))
        }
    }
}
