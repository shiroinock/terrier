import AppKit
import Observation
import TerrierKit

/// 保管庫の画面の状態。開いた中身と鍵は、ここだけがメモリーに持ち、閉じたら捨てる。
/// 中身・題・ID は、ログにも、置き場にも、控えにも書かない。
@MainActor
@Observable
final class VaultModel {
    enum State: Equatable {
        case none                 // 置き場に保管庫が無い
        case waiting              // 鍵を包んだファイルが、iCloud からまだ落ちてきていない
        case damaged
        case closed
        case opening
        case open
    }

    private(set) var state: State = .none
    private(set) var library: VaultLibrary?
    private(set) var problems = VaultStore.Problems()
    /// 閉じた画面に出す知らせ
    private(set) var message: String?
    private(set) var trial: String?
    /// 選んでいるフォルダ(nil は「フォルダの外」)
    var folder: String? { didSet { if oldValue != folder, let s = selection, !shown.contains(where: { $0.id == s }) { selection = nil } } }
    var selection: String?
    var search = ""

    @ObservationIgnored let quick: VaultQuickKey
    @ObservationIgnored private let stateDir: URL
    @ObservationIgnored private var store: VaultStore?
    @ObservationIgnored private var key: VaultKey?
    @ObservationIgnored private(set) var root: URL?
    @ObservationIgnored private var token = 0
    @ObservationIgnored private var idle: Task<Void, Never>?
    @ObservationIgnored private var lastUse = Date()
    @ObservationIgnored private var pictures = NSCache<NSString, NSImage>()
    /// 触らないでいると閉じるまでの時間
    @ObservationIgnored var idleLimit: TimeInterval = 10 * 60

    init(quick: VaultQuickKey = SecureEnclaveQuickKey(), stateDir: URL? = nil) {
        self.quick = quick
        self.stateDir = stateDir ?? FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0].appendingPathComponent("dev.shiroinock.terrier/vault")
        pictures.totalCostLimit = 128 << 20
        // 画面のロック・スリープ・ユーザーの切り替え・終了で閉じる
        let ws = NSWorkspace.shared.notificationCenter
        for n in [NSWorkspace.willSleepNotification, NSWorkspace.screensDidSleepNotification, NSWorkspace.sessionDidResignActiveNotification] {
            ws.addObserver(self, selector: #selector(leave), name: n, object: nil)
        }
        DistributedNotificationCenter.default().addObserver(self, selector: #selector(leave), name: .init("com.apple.screenIsLocked"), object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(leave), name: NSApplication.willTerminateNotification, object: nil)
    }

    @objc private func leave() { close() }

    var canUseTouchID: Bool { store.map { quick.isEnrolled($0.envelope.vaultID) } ?? false }

    // MARK: 開ける・閉じる

    /// 置き場にある保管庫を見る(中身は読まない)。置き場を選び直したら、閉じる
    func look(root: URL?) {
        if root != self.root { close(); store = nil; self.root = root }
        guard state != .open, state != .opening else { return }
        guard let root else { state = .none; return }
        do {
            switch try VaultStore.all(root: root).first {
            case nil: state = .none; store = nil
            case .waiting: state = .waiting
            case .damaged, .unreadable: state = .damaged
            case .ready(let s): store = s; state = .closed
            }
        } catch { state = .damaged }
    }

    func open(recovery text: String) async {
        guard let store, state == .closed else { return }
        await start { try store.unlock(VaultRecoveryCode(text)) }
        guard state == .open, let key, quick.isAvailable else { return }
        // 次からは Touch ID で開けられるようにする。できなくても、開いたままにする
        let id = store.envelope.vaultID, quick = self.quick
        do {
            try key.withMaster { p in
                var d = Data(p)
                defer { d.resetBytes(in: 0..<d.count) }
                try quick.enroll(id, master: d)
            }
        } catch { message = "Touch ID で開ける用意ができなかった。次も Recovery Key を入れる" }
    }

    func openWithTouchID() async {
        guard let store, state == .closed else { return }
        let id = store.envelope.vaultID, quick = self.quick
        await start {
            var d = try quick.unlock(id, reason: "保管庫を開く")
            defer { d.resetBytes(in: 0..<d.count) }
            return try VaultKey(vaultID: id, master: d)
        }
    }

    private func start(_ unlock: @escaping @Sendable () throws -> VaultKey) async {
        guard let store else { return }
        token += 1
        let token = self.token, seen = remembered(store)
        state = .opening
        message = nil
        let r = await Task.detached(priority: .userInitiated) {
            Result { () -> (VaultKey, VaultStore.Contents, VaultLibrary) in
                let key = try unlock()
                var c = store.open(key, remembered: seen)
                // 写したままの束は鍵で守られていないので、初めて開いたときに、鍵付きの束に置き換える
                if c.needsSealing, !c.problems.mayBeStale {
                    try store.compact(c, key: key)
                    c = store.open(key, remembered: c.clock)
                }
                return (key, c, VaultLibrary(c))
            }
        }.value
        // 待っているあいだに閉じられた(画面のロックなど)なら、開かない
        guard token == self.token else { return }
        switch r {
        case .success(let (key, contents, library)):
            self.key = key
            show(contents, library)
            state = .open
            touch()
            watchIdle()
        case .failure(let e):
            state = .closed
            message = Self.text(e)
        }
    }

    private func show(_ c: VaultStore.Contents, _ l: VaultLibrary) {
        problems = c.problems
        library = l
        remember(c.clock)
        if folder.map({ l.entries[$0]?.isFolder != true }) ?? true { folder = l.roots.first }
        if let s = selection, l.entries[s] == nil { selection = nil }
    }

    /// iCloud から届いた変更を読み直す
    func reload() async {
        guard state == .open, let store, let key else { return }
        let token = self.token, seen = remembered(store)
        let (c, l) = await Task.detached(priority: .userInitiated) { let c = store.open(key, remembered: seen); return (c, VaultLibrary(c)) }.value
        guard token == self.token else { return }
        show(c, l)
    }

    func close() {
        token += 1
        idle?.cancel()
        key = nil
        library = nil
        problems = .init()
        selection = nil
        folder = nil
        search = ""
        trial = nil
        message = nil
        pictures.removeAllObjects()
        if state == .open || state == .opening { state = .closed }
    }

    static func text(_ e: Error) -> String? {
        switch e {
        case VaultError.badRecoveryCode: return "Recovery Key の形が違う(nou-v1. で始まる、点で区切った 3 つの部分)"
        case VaultError.wrongRecoveryKey: return "この保管庫の Recovery Key ではない"
        case VaultError.unsupported: return "この版のアプリでは開けない保管庫"
        case VaultQuickKeyError.cancelled: return nil
        case VaultQuickKeyError.needsRecovery: return "Touch ID では開けなかった(指紋を登録し直したときなど)。Recovery Key を入れる"
        default: return "保管庫を開けなかった"   // くわしい中身(パスなど)は出さない
        }
    }

    // MARK: 触らないでいたら閉じる

    func touch() { lastUse = Date() }

    private func watchIdle() {
        idle?.cancel()
        idle = Task { [weak self] in
            while !Task.isCancelled {
                guard let self else { return }
                let left = self.idleLimit - Date().timeIntervalSince(self.lastUse)
                if left <= 0 { self.close(); self.message = "しばらく触らなかったので閉じた"; return }
                try? await Task.sleep(for: .seconds(max(0.05, min(left, 30))))
            }
        }
    }

    // MARK: 眺める

    var shown: [VaultLibrary.Entry] {
        guard let l = library else { return [] }
        if !search.trimmingCharacters(in: .whitespaces).isEmpty { return l.search(search) }
        guard let folder else { return l.loose }
        return (l.children[folder] ?? []).compactMap { l.entries[$0.id] }
    }

    func isArchived(_ id: String) -> Bool {
        guard let folder, let l = library else { return false }
        return l.children[folder]?.first { $0.id == id }?.archived ?? false
    }

    var selected: VaultLibrary.Entry? { selection.flatMap { library?.entries[$0] } }

    /// ほかの資料へ移る(関係・フォルダの行から)
    func go(to id: String) {
        guard let l = library, let e = l.entries[id] else { return }
        search = ""
        if e.isFolder { folder = id; selection = nil } else {
            if l.children[folder ?? ""]?.contains(where: { $0.id == id }) != true { folder = l.parents[id]?.first { l.entries[$0]?.isFolder == true } }
            selection = id
        }
    }

    /// 画像を、メモリーの中だけで開く
    func picture(_ p: VaultLibrary.Picture, of item: String) async -> NSImage? {
        guard let store, let key else { return nil }
        if let i = pictures.object(forKey: p.id as NSString) { return i }
        let token = self.token
        let image = await Task.detached(priority: .userInitiated) { () -> NSImage? in
            guard let d = try? key.openAttachment(id: p.id, itemID: item, nonce: p.nonce, ciphertext: store.blob(p.id)),
                  let src = CGImageSourceCreateWithData(d as CFData, [kCGImageSourceShouldCache: false] as CFDictionary),
                  let i = CGImageSourceCreateThumbnailAtIndex(src, 0, [kCGImageSourceCreateThumbnailFromImageAlways: true, kCGImageSourceShouldCacheImmediately: true,
                                                                      kCGImageSourceCreateThumbnailWithTransform: true, kCGImageSourceThumbnailMaxPixelSize: 2400] as CFDictionary) else { return nil }
            return NSImage(cgImage: i, size: NSSize(width: i.width / 2, height: i.height / 2))
        }.value
        guard token == self.token, let image else { return nil }
        pictures.setObject(image, forKey: p.id as NSString, cost: Int(image.size.width * image.size.height * 16))
        return image
    }

    // MARK: Touch ID を、作り物の鍵で試す

    func tryTouchID() async {
        let quick = self.quick, id = "trial-\(UUID().uuidString)"
        trial = "指を当てる…"
        let r = await Task.detached { () -> Result<Bool, Error> in
            defer { quick.forget(id) }
            return Result {
                let fake = Data((0..<32).map { _ in UInt8.random(in: 0...255) })
                try quick.enroll(id, master: fake)
                return try quick.unlock(id, reason: "作り物の鍵で Touch ID を試す") == fake
            }
        }.value
        switch r {
        case .success(true): trial = "Touch ID で開けた(作り物の鍵)"
        case .success(false): trial = "開けたが、中身が合わなかった"
        case .failure(VaultQuickKeyError.cancelled): trial = "取り消した"
        case .failure: trial = "Touch ID では開けられなかった"
        }
    }

    // MARK: 前に見えていた番号(中身は分からない。置き場が巻き戻ったら気付くため)

    private func clockFile(_ id: String) -> URL { stateDir.appendingPathComponent("\(id).seen.json") }

    private func remembered(_ s: VaultStore) -> VaultStore.Clock {
        (try? JSONDecoder().decode(VaultStore.Clock.self, from: Data(contentsOf: clockFile(s.envelope.vaultID)))) ?? [:]
    }

    private func remember(_ c: VaultStore.Clock) {
        guard let store, let d = try? JSONEncoder().encode(c) else { return }
        try? FileManager.default.createDirectory(at: stateDir, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        try? d.write(to: clockFile(store.envelope.vaultID), options: .atomic)
    }
}
