import CryptoKit
import Foundation
import LocalAuthentication

/// 次から Recovery Key を入れずに開けるための、この Mac だけの控え。
public protocol VaultQuickKey: Sendable {
    var isAvailable: Bool { get }
    func isEnrolled(_ vaultID: String) -> Bool
    func enroll(_ vaultID: String, master: Data) throws
    /// 認証の画面を出し、鍵を返す。画面の外で呼ぶ(答えるまで戻らない)
    func unlock(_ vaultID: String, reason: String) throws -> Data
    func forget(_ vaultID: String)
    /// 出ている認証の画面をしまう
    func cancel()
}

public enum VaultQuickKeyError: Error, Equatable {
    case cancelled
    /// 指紋を登録し直した・別の Mac の控えなど。Recovery Key で開け直す
    case needsRecovery
}

/// 保管庫の鍵を、Secure Enclave の鍵で包んで、この Mac の中(置き場の外)に置く。
/// Secure Enclave の鍵は取り出せず、使うたびに Touch ID が要る。
///
/// キーチェーンの生体認証つきの項目は、ad-hoc 署名のアプリでは使えない(新しい方式は entitlement が無いと断られ、
/// 従来の方式は条件が効かない)ので、使わない。
public struct SecureEnclaveQuickKey: VaultQuickKey {
    /// 開け方の決まりは、ここだけで決める。`.userPresence` にすると、Mac のログインのパスワードでも開けられる。
    /// 変えたら `scheme` も変える(前の控えは使えなくなり、Recovery Key を 1 回入れれば包み直される)。
    static let policy: SecAccessControlCreateFlags = .biometryCurrentSet
    static let authentication: LAPolicy = .deviceOwnerAuthenticationWithBiometrics
    static let scheme = "biometry-1"

    private struct Stored: Codable { let scheme: String, enclaveKey, publicKey, sealed: Data }

    private final class Asking: @unchecked Sendable {
        private let lock = NSLock()
        private var context: LAContext?
        func set(_ c: LAContext?) { lock.lock(); context = c; lock.unlock() }
        func cancel() { lock.lock(); let c = context; context = nil; lock.unlock(); c?.invalidate() }
    }

    private let asking = Asking()
    private let dir: URL
    public init(dir: URL? = nil) {
        self.dir = dir ?? FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0].appendingPathComponent("dev.shiroinock.terrier/vault")
    }

    public var isAvailable: Bool { SecureEnclave.isAvailable && LAContext().canEvaluatePolicy(Self.authentication, error: nil) }

    public func isEnrolled(_ id: String) -> Bool { stored(id) != nil }

    public func enroll(_ id: String, master: Data) throws {
        guard let url = file(id), let access = SecAccessControlCreateWithFlags(nil, kSecAttrAccessibleWhenUnlockedThisDeviceOnly, [.privateKeyUsage, Self.policy], nil) else { throw VaultError.damaged("鍵の条件") }
        let enclave = try SecureEnclave.P256.KeyAgreement.PrivateKey(accessControl: access)
        // 包むのは公開鍵でできるので、ここでは認証は要らない
        let once = P256.KeyAgreement.PrivateKey()
        let wrap = Self.wrap(try once.sharedSecretFromKeyAgreement(with: enclave.publicKey), id)
        let sealed = try AES.GCM.seal(master, using: wrap, authenticating: Data(id.utf8)).combined!
        let data = try JSONEncoder().encode(Stored(scheme: Self.scheme, enclaveKey: enclave.dataRepresentation, publicKey: once.publicKey.rawRepresentation, sealed: sealed))
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        try data.write(to: url, options: .atomic)
        try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: url.path)
        var u = url, v = URLResourceValues()
        v.isExcludedFromBackup = true
        try? u.setResourceValues(v)
    }

    public func unlock(_ id: String, reason: String) throws -> Data {
        guard let s = stored(id) else { throw VaultQuickKeyError.needsRecovery }
        let c = LAContext()
        c.localizedReason = reason
        asking.set(c)
        defer { asking.set(nil) }
        c.localizedFallbackTitle = ""   // 「パスワードを使う」を出さない
        do {
            let enclave = try SecureEnclave.P256.KeyAgreement.PrivateKey(dataRepresentation: s.enclaveKey, authenticationContext: c)
            let shared = try enclave.sharedSecretFromKeyAgreement(with: P256.KeyAgreement.PublicKey(rawRepresentation: s.publicKey))
            return try AES.GCM.open(AES.GCM.SealedBox(combined: s.sealed), using: Self.wrap(shared, id), authenticating: Data(id.utf8))
        } catch let e as LAError where [.userCancel, .appCancel, .systemCancel, .invalidContext, .notInteractive, .authenticationFailed].contains(e.code) {
            throw VaultQuickKeyError.cancelled
        } catch {
            throw VaultQuickKeyError.needsRecovery
        }
    }

    public func cancel() { asking.cancel() }

    public func forget(_ id: String) { if let u = file(id) { try? FileManager.default.removeItem(at: u) } }

    private static func wrap(_ s: SharedSecret, _ id: String) -> SymmetricKey {
        s.hkdfDerivedSymmetricKey(using: SHA256.self, salt: Data("terrier-vault-quick-key-v1".utf8), sharedInfo: Data(id.utf8), outputByteCount: 32)
    }

    private func file(_ id: String) -> URL? { VaultStore.isSafeName(id) ? dir.appendingPathComponent("\(id).key") : nil }

    private func stored(_ id: String) -> Stored? {
        guard let u = file(id), let d = try? Data(contentsOf: u), let s = try? JSONDecoder().decode(Stored.self, from: d), s.scheme == Self.scheme else { return nil }
        return s
    }
}
