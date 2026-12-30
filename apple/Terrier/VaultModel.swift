import AppKit
import Observation
import TerrierKit

/// 開いているあいだだけ鍵を貸す。閉じたら空になるので、待っていた読み込みがあとから終わっても、もう復号できない
final class VaultKeyHolder: @unchecked Sendable {
    private let lock = NSLock()
    private var key: VaultKey?
    init(_ k: VaultKey) { key = k }
    func use<R>(_ body: (VaultKey) throws -> R) rethrows -> R? { lock.lock(); let k = key; lock.unlock(); return try k.map(body) }
    func clear() { lock.lock(); key = nil; lock.unlock() }
}

/// 開けている途中でやめた印
private final class Opening: @unchecked Sendable {
    private let lock = NSLock()
    private var stopped = false
    func stop() { lock.lock(); stopped = true; lock.unlock() }
    func check() throws { lock.lock(); defer { lock.unlock() }; if stopped { throw VaultQuickKeyError.cancelled } }
}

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
    /// 写したままの束を使っている:数を人に見せ、合っていれば取り込みを確定する
    private(set) var imported: VaultStore.Imported?
    private(set) var sealing = false
    /// 書きかけ。閉じるときは、保管庫の鍵で暗号化してこの Mac の中に控え、次に開いたときに戻す
    var draft: VaultDraft?
    private(set) var busy = false
    /// 足す画像を読んでいる(読み終えるまで、保存を待ってもらう)
    private(set) var loadingPictures = false
    /// 詰め直したが、前のファイルはまだ消していない(iCloud に上がるのを待っている)
    private(set) var waitingToPurge = false
    /// 要らなくなったファイルを片付けられなかった
    private(set) var untidy = false
    /// 閉じた画面に出す知らせ
    private(set) var message: String?
    private(set) var trial: String?
    /// 読み直すたびに増える(開けなかった画像を、もう一度試すため)
    private(set) var revision = 0
    /// 閉じるたびに増える(入れかけの Recovery Key を、画面から消すため)
    private(set) var closings = 0
    /// 読めない・まだ落ちてきていない、ほかの保管庫の数
    private(set) var otherVaults = 0
    var tag: String? { didSet { if tag != nil { search = "" } } }
    /// 選んでいるフォルダ(nil は「フォルダの外」)
    var folder: String? { didSet { if oldValue != folder, let s = selection, !shown.contains(where: { $0.id == s }) { selection = nil } } }
    var selection: String?
    var search = "" { didSet { if !search.isEmpty { tag = nil } } }

    @ObservationIgnored let quick: VaultQuickKey
    @ObservationIgnored private let stateDir: URL
    @ObservationIgnored private var stores: [VaultStore] = []
    @ObservationIgnored private var store: VaultStore?   // 開いているもの
    @ObservationIgnored private var key: VaultKeyHolder?
    @ObservationIgnored private var writer = VaultStore.Writer()
    @ObservationIgnored private var draftAtStart: VaultDraft?
    /// 書いている途中の仕事。閉じても終わりまで行くので、開き直すときは待つ
    @ObservationIgnored private var writing: Task<Void, Never>?
    @ObservationIgnored private var inputs: Any?
    @ObservationIgnored private var opening: Opening?
    @ObservationIgnored private var reloading = false
    @ObservationIgnored private var reloadAgain = false
    @ObservationIgnored private var fetching: Task<Void, Never>?
    /// 落ちてきていないものがあるとき、見に行く間隔
    @ObservationIgnored var fetchEvery: Duration = .seconds(5)
    /// 画像は iCloud を待つことがある。ほかの裏の仕事をふさがないように、別の列で少しずつ読む
    @ObservationIgnored private let reading: OperationQueue = { let q = OperationQueue(); q.maxConcurrentOperationCount = 3; q.qualityOfService = .userInitiated; return q }()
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
        DistributedNotificationCenter.default().addObserver(self, selector: #selector(leave), name: .init("com.apple.screenIsLocked"), object: nil,
                                                            suspensionBehavior: .deliverImmediately)   // 前に出ていないときも、すぐ受け取る
        NotificationCenter.default.addObserver(self, selector: #selector(leave), name: NSApplication.willTerminateNotification, object: nil)
    }

    @objc private func leave() { close() }

    /// Touch ID で開けられるもの
    private var enrolled: VaultStore? {
        // いくつもあれば、最後に開いたもの(ほかは Recovery Key で開くと、次からそれになる)
        func opened(_ s: VaultStore) -> Date { (try? FileManager.default.attributesOfItem(atPath: clockFile(s.envelope.vaultID).path))?[.modificationDate] as? Date ?? .distantPast }
        return stores.filter { quick.isEnrolled($0.envelope.vaultID) }.max { opened($0) < opened($1) }
    }
    var canUseTouchID: Bool { enrolled != nil }

    // MARK: 開ける・閉じる

    /// 置き場にある保管庫を見る(中身は読まない)。置き場を選び直したら、閉じる
    func look(root: URL?) {
        if root != self.root { close(); stores = []; self.root = root }
        guard state != .open, state != .opening else { return }
        otherVaults = 0
        guard let root else { state = .none; return }
        do {
            let all = try VaultStore.all(root: root)
            stores = all.compactMap { if case .ready(let s) = $0 { return s } else { return nil } }
            otherVaults = stores.isEmpty ? 0 : all.count - stores.count
            state = !stores.isEmpty ? .closed : all.isEmpty ? .none : all.contains { if case .waiting = $0 { return true } else { return false } } ? .waiting : .damaged
        } catch { state = .damaged }
    }

    func open(recovery text: String) async {
        guard state == .closed else { return }
        let code: VaultRecoveryCode
        do { code = try VaultRecoveryCode(text) } catch { message = Self.text(error); return }
        // Recovery Key には保管庫の ID が入っているので、いくつあっても選ばせなくてよい
        guard let store = stores.first(where: { $0.envelope.vaultID == code.vaultID }) else { message = Self.text(VaultError.wrongRecoveryKey); return }
        await start(store) { try store.unlock(code) }
        guard state == .open, let key, quick.isAvailable else { return }
        // 次からは Touch ID で開けられるようにする。できなくても、開いたままにする
        let id = store.envelope.vaultID, quick = self.quick
        do {
            try key.use { k in
                try k.withMaster { p in
                    var d = Data(p)
                    defer { d.resetBytes(in: 0..<d.count) }
                    try quick.enroll(id, master: d)
                }
            }
        } catch { message = "Touch ID で開ける用意ができなかった。次も Recovery Key を入れる" }
    }

    func openWithTouchID() async {
        guard let store = enrolled, state == .closed else { return }
        let id = store.envelope.vaultID, quick = self.quick
        await start(store, touchID: true) {
            var d = try quick.unlock(id, reason: "保管庫を開く")
            defer { d.resetBytes(in: 0..<d.count) }
            return try VaultKey(vaultID: id, master: d)
        }
    }

    private func start(_ store: VaultStore, touchID: Bool = false, _ unlock: @escaping @Sendable () throws -> VaultKey) async {
        token += 1
        let token = self.token, seen = remembered(store), kept = draftFile(store.envelope.vaultID)
        let opening = Opening()
        self.opening = opening
        state = .opening
        message = nil
        await writing?.value
        guard token == self.token else { return }
        let r = await Task.detached(priority: .userInitiated) {
            Result { () -> (VaultKeyHolder, VaultStore.Contents, VaultLibrary, Bool, VaultDraft?) in
                let key = try unlock()
                try opening.check()
                let c = store.open(key, remembered: seen)
                // Recovery Key は、鍵を包んだものと照らし済み。それで 1 つも開けないのは、ファイルのほうが壊れている(開いて知らせる)
                if touchID, c.isWrongKey { throw VaultQuickKeyError.needsRecovery }
                try opening.check()
                // できなくても(読むだけの置き場・容量の不足)、眺められるようにする
                let tidy = Self.tidy(store, c, key)
                var draft = (try? Data(contentsOf: kept)).flatMap { try? VaultDraft(sealed: $0, key: key) }
                if draft?.isSaved(in: c) == true { draft = nil; try? FileManager.default.removeItem(at: kept) }
                return (VaultKeyHolder(key), c, VaultLibrary(c), tidy, draft)
            }
        }.value
        // 待っているあいだに閉じられた(画面のロックなど)なら、開かない
        guard token == self.token else { return }
        self.opening = nil
        switch r {
        case .success(let (key, contents, library, tidy, draft)):
            self.store = store
            self.key = key
            writer = VaultStore.Writer()
            show(contents, library)
            folder = library.roots.first
            state = .open
            untidy = !tidy
            if let draft {
                self.draft = draft
                message = "前に閉じたときの書きかけを戻した。まだ保存していない"
            }
            touch()
            watchIdle()
            watchInputs()
        case .failure(let e):
            state = .closed
            message = Self.text(e)
        }
    }

    /// 要らなくなったファイルを片付ける(新しい束が iCloud に上がるまでは、何も消えない)
    nonisolated private static func tidy(_ store: VaultStore, _ c: VaultStore.Contents, _ key: VaultKey) -> Bool {
        do { try store.sweep(c, key: key); return true } catch { return false }
    }

    /// 取り込みを確定してよいか:全部開けて、画像もそろっている
    var canSeal: Bool { imported.map { !problems.mayBeStale && $0.opened == $0.records && $0.present == $0.pictures } ?? false }

    /// 写したままの束を、鍵付きの束に置き換える。人が数を確かめてから押す
    /// - Parameter confirmed: 人が確かめたときに見えていた数
    func seal(_ confirmed: VaultStore.Imported) async {
        guard state == .open, imported != nil, !sealing, let store, let key else { return }
        guard imported == confirmed else { return message = Self.changedWhileAsking }
        guard canSeal else { return }
        sealing = true
        message = nil
        let token = self.token, seen = remembered(store)
        let failed = await Task.detached(priority: .userInitiated) { () -> String? in
            key.use { k -> String? in
                let c = store.open(k, remembered: seen)
                guard c.needsSealing else { return nil }
                // 見せた数と違うものを、確定しない
                guard c.imported == confirmed, !c.problems.mayBeStale else { return Self.changedWhileAsking }
                do { try store.compact(c, key: k); return nil } catch {
                    // 束は書けていて、前のファイルの片付けだけができなかったのなら、確定はできている(片付けは、次に開いたときにまた試す)
                    return store.open(k, remembered: seen).needsSealing ? "取り込みを確定できなかった(置き場に書けない・空きが足りないなど)。写したものは、そのまま残っている" : nil
                }
            } ?? nil
        }.value
        sealing = false
        guard token == self.token else { return }
        await reload()
        if token == self.token { message = failed }
    }

    nonisolated private static let changedWhileAsking = "数を見せたあとに、置き場の中身が変わった。もう一度確かめてから、取り込みを確定する"

    private func show(_ c: VaultStore.Contents, _ l: VaultLibrary) {
        problems = c.problems
        imported = c.imported
        waitingToPurge = waitingToPurge && c.hasLeftovers
        library = l
        remember(c.clock)
        revision += 1
        // nil は「フォルダの外」を選んでいる
        if let f = folder, l.entries[f]?.isFolder != true { folder = l.roots.first }
        if let s = selection, l.entries[s] == nil { selection = nil }
        // 落ちてくるのを待っているものがあれば、しばらくして読み直す
        fetching?.cancel()
        guard !c.problems.waiting.isEmpty else { return }
        fetching = Task { [weak self, fetchEvery] in
            try? await Task.sleep(for: fetchEvery)
            if !Task.isCancelled { await self?.reload() }
        }
    }

    /// iCloud から届いた変更を読み直す
    func reload() async {
        guard state == .open, let store, let key else { return }
        // 1 つずつ読む(先に始めた古い結果が、あとから上書きしないように)
        guard !reloading else { reloadAgain = true; return }
        reloading = true
        let token = self.token, seen = remembered(store)
        let r = await Task.detached(priority: .userInitiated) {
            key.use { k -> (VaultStore.Contents, VaultLibrary, Bool) in
                let c = store.open(k, remembered: seen)
                return (c, VaultLibrary(c), Self.tidy(store, c, k))
            }
        }.value
        reloading = false
        let again = reloadAgain
        reloadAgain = false
        if token == self.token, let r { show(r.0, r.1); untidy = !r.2 }
        if again { await reload() }
    }

    /// 人が閉じるとき。書きかけを控えられなければ、閉じない(ロックなどでは、控えられなくても閉じる)
    func closeByPerson() {
        if keepDraft() { close() } else { message = "書きかけを控えられないので、閉じていない(空きが足りないなど)。保存するか、取り消してから閉じる" }
    }

    func close() {
        let kept = keepDraft()
        token += 1
        closings += 1
        if opening != nil { quick.cancel() }
        opening?.stop()
        opening = nil
        fetching?.cancel()
        idle?.cancel()
        if let inputs { NSEvent.removeMonitor(inputs) }
        inputs = nil
        key?.clear()
        key = nil
        store = nil
        reading.cancelAllOperations()
        library = nil
        problems = .init()
        imported = nil
        untidy = false
        draft = nil
        draftAtStart = nil
        busy = false
        waitingToPurge = false
        selection = nil
        folder = nil
        search = ""
        tag = nil
        trial = nil
        // スリープなどで続けて呼ばれても、前の知らせを消さない
        if state == .open || state == .opening { message = kept ? nil : "閉じるときに、書きかけを控えられなかった(空きが足りないなど)。保存していない分は残っていない" }
        pictures.removeAllObjects()
        if state == .open || state == .opening { state = .closed }
    }

    static func text(_ e: Error) -> String? {
        switch e {
        case VaultError.badRecoveryCode: return "Recovery Key の形が違う(nou-v1. で始まる、点で区切った 3 つの部分)"
        case VaultError.wrongRecoveryKey: return "この保管庫の Recovery Key ではない"
        case VaultError.incomplete: return "まだ届いていない・読めないファイルがあるので、できなかった"
        case VaultEditError.empty: return "題・URL・本文・画像のどれかを入れる"
        case VaultEditError.cycle: return "フォルダを、自分の中のフォルダには入れられない"
        case VaultEditError.notEmpty: return "中身のあるフォルダは消せない。先に中を空にする"
        case VaultEditError.changed: return "別の Mac で直されていた。読み直したので、確かめてからもう一度"
        case VaultEditError.notSealed: return "取り込みを確定してから直せる"
        case VaultEditError.badPicture: return "画像は JPEG・PNG・WebP・GIF・AVIF の、1 枚 10MB まで"
        case VaultEditError.pictureGone(let name): return "画像「\(name)」は、書いているあいだに別の Mac で捨てられた。この画像を外してから保存する"
        case VaultEditError.pictureMissing: return "開けない画像がある(iCloud からまだ落ちてきていないかもしれない)ので、外に出さなかった"
        case VaultError.unsupported: return "この版のアプリでは開けない保管庫"
        case VaultQuickKeyError.cancelled: return nil
        case VaultQuickKeyError.needsRecovery: return "Touch ID では開けなかった(指紋を登録し直したときなど)。Recovery Key を入れる"
        default: return "保管庫を開けなかった"   // くわしい中身(パスなど)は出さない
        }
    }

    // MARK: 足す・直す・消す

    /// 写したままの束を使っているあいだは、直さない(先に、人が数を確かめて、取り込みを確定する)
    var canEdit: Bool { state == .open && imported == nil && !busy && draft == nil }

    func add(folder isFolder: Bool) { guard canEdit else { return }; begin(VaultDraft(folder: isFolder, in: folder)) }

    private func begin(_ d: VaultDraft) { message = nil; draft = d; draftAtStart = d }

    func edit(_ id: String) async {
        guard canEdit, let r = await work({ try $0.draft(id, $1) }) else { return }
        if case .success(let d) = r { if draft == nil { begin(d) } } else { await reload(); report(r) }
    }

    func cancelEdit() {
        draft = nil
        draftAtStart = nil
        if let store { try? FileManager.default.removeItem(at: draftFile(store.envelope.vaultID)) }
    }

    /// 直したところがある(戻した書きかけは、いつも「ある」)
    var isDirty: Bool { draft != nil && draft != draftAtStart }

    func save() async {
        guard let d = draft, !busy, !loadingPictures, let store else { return }
        let kept = draftFile(store.envelope.vaultID)
        // 保存しているあいだに画面のロックで閉じても、書けたのなら控えは要らない。書けなければ残る
        let r = await work({ e, c in
            let two = try e.save(d, after: c)
            try? FileManager.default.removeItem(at: kept)
            return two
        }, afterClosing: { ok in
            // 開き直していたら、そちらが「もう保存した書きかけ」と見分ける(`isSaved`)
            if ok, self.state == .closed { try? FileManager.default.removeItem(at: kept) }
        })
        guard let r else { return }
        if case .success(let two) = r {
            draft = nil
            draftAtStart = nil
            await reload()
            if library?.entries[d.id] != nil { go(to: d.id) }
            if two { message = "別の Mac でも直されていた。両方の版を残したので、どちらにするかを選ぶ" }
        } else { report(r) }
    }

    func delete(_ e: VaultLibrary.Entry) async {
        guard canEdit, let r = await work({ try $0.delete(e, after: $1) }) else { return }
        await reload()
        report(r)
    }

    func choose(_ c: VaultLibrary.Choice, of e: VaultLibrary.Entry) async {
        guard canEdit, let r = await work({ try $0.choose(c, of: e, after: $1) }) else { return }
        await reload()
        report(r)
    }

    /// 普通の資料にして、保管庫の外へ出す
    func takeOut(_ e: VaultLibrary.Entry) async {
        guard canEdit, let root, let key, let r = await work({ try $0.takeOut(e, root: root, after: $1, stillOpen: { key.use { _ in true } ?? false }) }) else { return }
        await reload()
        report(r)
        if case .success(let (_, removed)) = r {
            message = removed ? "普通の資料にして、外に出した。次に索引を作り直したあと、一覧に出る" : "普通の資料は書けたが、保管庫の側にも残っている(消せなかったか、別の Mac の直しが届いた)。両方にある"
        }
    }

    /// 前の版と、消したものの暗号文を、置き場から無くす
    func purge() async {
        guard canEdit, let store, let key else { return }
        busy = true
        message = nil
        let token = self.token, seen = remembered(store)
        let r = await Task.detached(priority: .userInitiated) {
            Result { try key.use { k -> Bool in
                let c = store.open(k, remembered: seen)
                guard !c.needsSealing else { throw VaultEditError.notSealed }
                // 詰め直しはできて、片付けだけができなかったのなら、次に開いたときにまた試す
                do { try store.compact(c, key: k) } catch VaultError.leftovers {}
                return store.open(k, remembered: seen).hasLeftovers
            } ?? false }
        }.value
        guard token == self.token else { return }
        busy = false
        if case .success(let left) = r { waitingToPurge = left }
        await reload()
        report(r)
        if case .success = r, !waitingToPurge { message = "前の版と、消したものを、置き場から捨てた" }
    }

    func addPictures(_ urls: [URL]) async {
        guard !loadingPictures else { return }
        let token = draft?.token
        loadingPictures = true
        defer { loadingPictures = false }
        let made = await Task.detached(priority: .userInitiated) {
            urls.map { u -> VaultDraft.NewPicture? in
                let size = (try? u.resourceValues(forKeys: [.fileSizeKey]))?.fileSize ?? .max
                return size > 10 << 20 ? nil : (try? Data(contentsOf: u)).flatMap { try? VaultDraft.NewPicture(filename: u.lastPathComponent, data: $0) }
            }
        }.value
        // 読んでいるあいだに、別の書きかけに替わっていたら足さない
        guard let token, draft?.token == token else { return }
        draft?.added += made.compactMap { $0 }
        message = made.contains { $0 == nil } ? Self.text(VaultEditError.badPicture) : nil
    }

    /// いまの置き場を開き直してから、1 つずつ行う。待っているあいだに閉じられたら nil
    private func work<R: Sendable>(_ body: @escaping @Sendable (VaultEditor, VaultStore.Contents) throws -> R, afterClosing: (Bool) -> Void = { _ in }) async -> Result<R, Error>? {
        guard state == .open, !busy, let store, let key else { return nil }
        busy = true
        message = nil
        let token = self.token, seen = remembered(store), writer = self.writer
        let job = Task.detached(priority: .userInitiated) {
            Result { try key.use { k in try body(VaultEditor(store: store, key: k, writer: writer), store.open(k, remembered: seen)) } }
        }
        writing = Task { _ = await job.value }
        let r = await job.value
        guard token == self.token else {
            if case .success(.some) = r { afterClosing(true) } else { afterClosing(false) }
            return nil
        }
        busy = false
        switch r {
        case .success(let v): return v.map { .success($0) }
        case .failure(let e): return .failure(e)
        }
    }

    private func report<R>(_ r: Result<R, Error>) {
        guard case .failure(let e) = r else { return }
        message = e is VaultError || e is VaultEditError ? Self.text(e) : "書けなかった(置き場に書けない・空きが足りないなど)。前のまま残っている"
    }

    private func draftFile(_ id: String) -> URL { stateDir.appendingPathComponent("\(id).draft") }

    /// 書きかけを、保管庫の鍵で暗号化して控える(画面のロックや、触らないで閉じたときに失わないため)
    private func keepDraft() -> Bool {
        guard let draft, isDirty, let store, let key else { return true }
        try? FileManager.default.createDirectory(at: stateDir, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        do { try key.use { try draft.sealed($0).write(to: draftFile(store.envelope.vaultID), options: .atomic) }; return true } catch { return false }
    }

    // MARK: 触らないでいたら閉じる

    func touch() { lastUse = Date() }

    /// スクロール・キー・クリックも「触った」と数える
    private func watchInputs() {
        if let inputs { NSEvent.removeMonitor(inputs) }
        inputs = NSEvent.addLocalMonitorForEvents(matching: [.scrollWheel, .keyDown, .leftMouseDown, .rightMouseDown, .mouseMoved]) { [weak self] e in
            MainActor.assumeIsolated { self?.touch() }
            return e
        }
    }

    private func watchIdle() {
        idle?.cancel()
        idle = Task { [weak self] in
            while !Task.isCancelled {
                guard let self else { return }
                let left = self.idleLimit - Date().timeIntervalSince(self.lastUse)
                if left <= 0 { self.close(); self.message = self.message ?? "しばらく触らなかったので閉じた"; return }
                try? await Task.sleep(for: .seconds(max(0.05, min(left, 30))))
            }
        }
    }

    // MARK: 眺める

    var shown: [VaultLibrary.Entry] {
        guard let l = library else { return [] }
        if !search.trimmingCharacters(in: .whitespaces).isEmpty { return l.search(search) }
        if let tag { return l.tagged(tag) }
        guard let folder else { return l.loose }
        return (l.children[folder] ?? []).compactMap { l.entries[$0.id] }
    }

    func isArchived(_ id: String) -> Bool {
        guard let folder, let l = library, search.isEmpty, tag == nil else { return false }
        return l.children[folder]?.first { $0.id == id }?.archived ?? false
    }

    /// 直す・消す相手。一覧で何も選んでいなければ、開いているフォルダ
    var target: VaultLibrary.Entry? {
        selected ?? (search.isEmpty && tag == nil ? folder.flatMap { library?.entries[$0] } : nil)
    }

    var selected: VaultLibrary.Entry? { selection.flatMap { library?.entries[$0] } }

    /// ほかの資料へ移る(関係・フォルダの行から)
    func go(to id: String) {
        guard let l = library, let e = l.entries[id] else { return }
        search = ""
        tag = nil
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
        let work = { () -> NSImage? in
            // 落ちてきていなければ、取り寄せを頼んで戻る(画面が、間を空けてもう一度聞く)。ほかの画像を待たせない
            guard store.hasBlob(p.id), let sealed = try? store.blob(p.id), let d = try? key.use({ try $0.openAttachment(id: p.id, itemID: item, nonce: p.nonce, ciphertext: sealed) }),
                  let src = CGImageSourceCreateWithData(d as CFData, [kCGImageSourceShouldCache: false] as CFDictionary),
                  let i = CGImageSourceCreateThumbnailAtIndex(src, 0, [kCGImageSourceCreateThumbnailFromImageAlways: true, kCGImageSourceShouldCacheImmediately: true,
                                                                      kCGImageSourceCreateThumbnailWithTransform: true, kCGImageSourceThumbnailMaxPixelSize: 2400] as CFDictionary) else { return nil }
            return NSImage(cgImage: i, size: NSSize(width: i.width / 2, height: i.height / 2))
        }
        let op = BlockOperation()
        // 見なくなった資料の画像は、順番が来ても読まない
        let image: NSImage? = await withTaskCancellationHandler { await withCheckedContinuation { done in
            nonisolated(unsafe) var made: NSImage?
            op.addExecutionBlock { [unowned op] in if !op.isCancelled { made = work() } }
            op.completionBlock = { done.resume(returning: made) }   // 取り消されても呼ばれる
            reading.addOperation(op)
        } } onCancel: { op.cancel() }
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
        guard let store, let d = try? JSONEncoder().encode(c.merging(remembered(store), uniquingKeysWith: max)) else { return }
        try? FileManager.default.createDirectory(at: stateDir, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        try? d.write(to: clockFile(store.envelope.vaultID), options: .atomic)
    }
}
