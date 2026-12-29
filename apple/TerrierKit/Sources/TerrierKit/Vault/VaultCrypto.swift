import CryptoKit
import Foundation

public enum VaultError: Error, Equatable {
    case badRecoveryCode          // 形が違う
    case wrongRecoveryKey         // 別の保管庫のもの、または違う鍵
    case unsupported(String)      // 知らない版・方式
    case damaged(String)          // 読めない・書き換えられている
    case duplicateID              // 1 回の変更に、同じ記録が 2 つある
    case strayPicture             // 画像を足す変更に、それを指す資料が入っていない
    case wrongVault               // 別の保管庫の鍵・中身を渡した
    case incomplete               // 足りないファイルがあるので、できない
    case leftovers            // 詰め直しはできたが、前のファイルを片付けられなかった
}

/// 保管庫の鍵を包んだもの。nou の envelope と同じ形
public struct VaultEnvelope: Codable, Equatable, Sendable {
    public let version: Int
    public let vaultID, kdf, salt, wrapAlgorithm, nonce, wrappedMasterKey, authVerifier: String

    enum CodingKeys: String, CodingKey {
        case version, kdf, salt, nonce
        case vaultID = "vault_id", wrapAlgorithm = "wrap_algorithm", wrappedMasterKey = "wrapped_master_key", authVerifier = "auth_verifier"
    }
}

/// 人が持っている Recovery Key(`nou-v1.<保管庫の ID>.<鍵>`)。画面に入れた文字から作り、すぐ捨てる
public struct VaultRecoveryCode: Sendable, CustomStringConvertible, CustomReflectable {
    public let vaultID: String
    let key: SymmetricKey

    public init(_ text: String) throws {
        let parts = text.trimmingCharacters(in: .whitespacesAndNewlines).split(separator: ".", omittingEmptySubsequences: false)
        guard parts.count == 3, parts[0] == "nou-v1", !parts[1].isEmpty,
              let raw = Data(base64URL: String(parts[2])), raw.count == 32 else { throw VaultError.badRecoveryCode }
        vaultID = String(parts[1])
        key = SymmetricKey(data: raw)
    }

    public var description: String { "VaultRecoveryCode(伏せる)" }
    public var customMirror: Mirror { Mirror(self, children: []) }
}

/// 開いた保管庫の鍵。持っているあいだだけ、暗号を開ける・作れる。`SymmetricKey` は、捨てるときに中身を消す。
///
/// 記録と画像の暗号は nou と同じ(AES-256-GCM。付帯データで、保管庫・記録・種類に結び付ける)。
public struct VaultKey: Sendable, CustomStringConvertible, CustomReflectable {
    public let vaultID: String
    private let master: SymmetricKey
    private let file: SymmetricKey

    public init(envelope e: VaultEnvelope, recovery: VaultRecoveryCode) throws {
        guard e.version == 1, e.kdf == "HKDF-SHA-256", e.wrapAlgorithm == "AES-256-GCM" else { throw VaultError.unsupported("鍵の包み方") }
        guard recovery.vaultID == e.vaultID else { throw VaultError.wrongRecoveryKey }
        guard let salt = Data(base64URL: e.salt) else { throw VaultError.damaged("salt") }
        let wrap = Self.derive(recovery.key, salt: salt, info: "nou-vault-master-key-wrap-v1")
        var raw: Data
        do {
            raw = try Self.open(nonce: e.nonce, ciphertext: e.wrappedMasterKey, key: wrap, aad: "nou-vault-key|v1|\(e.vaultID)")
        } catch { throw VaultError.wrongRecoveryKey }
        defer { raw.resetBytes(in: 0..<raw.count) }
        try self.init(vaultID: e.vaultID, master: raw)
    }

    /// Secure Enclave で包んでおいた鍵から戻すとき
    public init(vaultID: String, master raw: Data) throws {
        guard raw.count == 32 else { throw VaultError.damaged("鍵の長さ") }
        self.vaultID = vaultID
        master = SymmetricKey(data: raw)
        file = Self.derive(master, salt: Data("terrier-vault-file-salt-v1".utf8), info: vaultID)
    }

    public var description: String { "VaultKey(伏せる)" }
    public var customMirror: Mirror { Mirror(self, children: []) }

    /// Secure Enclave で包むために、鍵の中身を渡す。控えない
    public func withMaster<R>(_ body: (UnsafeRawBufferPointer) throws -> R) rethrows -> R { try master.withUnsafeBytes(body) }

    // MARK: 記録

    public func openRecord(id: String, type: String, nonce: String, ciphertext: String) throws -> Data {
        do { return try Self.open(nonce: nonce, ciphertext: ciphertext, key: master, aad: recordAAD(id, type)) } catch { throw VaultError.damaged("記録") }
    }

    public func sealRecord(id: String, type: String, plaintext: Data) throws -> (nonce: String, ciphertext: String) {
        try sealRecord(id: id, type: type, plaintext: plaintext, nonce: AES.GCM.Nonce())
    }

    func sealRecord(id: String, type: String, plaintext: Data, nonce: AES.GCM.Nonce) throws -> (nonce: String, ciphertext: String) {
        let b = try AES.GCM.seal(plaintext, using: master, nonce: nonce, authenticating: recordAAD(id, type))
        return (Data(b.nonce).base64URL, (b.ciphertext + b.tag).base64URL)
    }

    private func recordAAD(_ id: String, _ type: String) -> Data { Data("nou-vault-record|v1|\(vaultID)|\(id)|\(type)".utf8) }

    // MARK: 画像(暗号文は base64 にせず、そのままのファイル)

    public func ownerToken(itemID: String) -> String {
        "attachment_owner_" + Self.bytes(master, salt: "nou-vault-attachment-owner-salt-v1", info: itemID, count: 18).base64URL
    }

    public func openAttachment(id: String, itemID: String, nonce: String, ciphertext: Data) throws -> Data {
        guard let n = Data(base64URL: nonce) else { throw VaultError.damaged("画像") }
        do { return try Self.open(nonce: n, ciphertext: ciphertext, key: master, aad: attachmentAAD(id, itemID)) } catch { throw VaultError.damaged("画像") }
    }

    public func sealAttachment(id: String, itemID: String, plaintext: Data) throws -> (nonce: String, ciphertext: Data) {
        let b = try AES.GCM.seal(plaintext, using: master, authenticating: attachmentAAD(id, itemID))
        return (Data(b.nonce).base64URL, b.ciphertext + b.tag)
    }

    private func attachmentAAD(_ id: String, _ itemID: String) -> Data {
        Data("nou-vault-attachment|v1|\(vaultID)|\(ownerToken(itemID: itemID))|\(id)".utf8)
    }

    /// 関係の記録の ID。両端を知らなくても同じものに行き着き、外からは両端が分からない
    public func relationID(owner: String, source: String, target: String, type: String) -> String {
        "relation_" + Self.bytes(master, salt: "nou-vault-item-relation-id-salt-v1",
                                 info: "nou-vault-item-relation-id-v1|\(owner)|\(source)|\(target)|\(type)", count: 18).base64URL
    }

    // MARK: 置き場のファイル(terrier の形)。名前も結び付け、入れ替えに気付く

    private static let magic = Data("terrier-vault-1\n".utf8)

    func sealFile(_ plaintext: Data, name: String) throws -> Data {
        Self.magic + (try AES.GCM.seal(plaintext, using: file, authenticating: fileAAD(name)).combined!)
    }

    func openFile(_ data: Data, name: String) throws -> Data {
        guard data.starts(with: Self.magic) else { throw VaultError.damaged("ファイルの形") }
        do { return try AES.GCM.open(AES.GCM.SealedBox(combined: data.dropFirst(Self.magic.count)), using: file, authenticating: fileAAD(name)) } catch { throw VaultError.damaged("ファイル") }
    }

    private func fileAAD(_ name: String) -> Data { Data("terrier-vault-file|v1|\(vaultID)|\(name)".utf8) }

    // MARK: 下ごしらえ

    private static func derive(_ key: SymmetricKey, salt: Data, info: String) -> SymmetricKey {
        HKDF<SHA256>.deriveKey(inputKeyMaterial: key, salt: salt, info: Data(info.utf8), outputByteCount: 32)
    }

    private static func bytes(_ key: SymmetricKey, salt: String, info: String, count: Int) -> Data {
        HKDF<SHA256>.deriveKey(inputKeyMaterial: key, salt: Data(salt.utf8), info: Data(info.utf8), outputByteCount: count).withUnsafeBytes { Data($0) }
    }

    private static func open(nonce: String, ciphertext: String, key: SymmetricKey, aad: String) throws -> Data {
        try open(nonce: nonce, ciphertext: ciphertext, key: key, aad: Data(aad.utf8))
    }

    private static func open(nonce: String, ciphertext: String, key: SymmetricKey, aad: Data) throws -> Data {
        guard let n = Data(base64URL: nonce), let c = Data(base64URL: ciphertext) else { throw VaultError.damaged("base64") }
        return try open(nonce: n, ciphertext: c, key: key, aad: aad)
    }

    private static func open(nonce: Data, ciphertext: Data, key: SymmetricKey, aad: Data) throws -> Data {
        guard nonce.count == 12, ciphertext.count >= 16 else { throw VaultError.damaged("長さ") }
        let box = try AES.GCM.SealedBox(nonce: AES.GCM.Nonce(data: nonce), ciphertext: ciphertext.dropLast(16), tag: ciphertext.suffix(16))
        return try AES.GCM.open(box, using: key, authenticating: aad)
    }
}

extension Data {
    /// URL に使える base64(詰め物なし)
    init?(base64URL s: String) {
        var b = Array(s.utf8)
        for i in b.indices {
            switch b[i] {
            case UInt8(ascii: "-"): b[i] = UInt8(ascii: "+")
            case UInt8(ascii: "_"): b[i] = UInt8(ascii: "/")
            case UInt8(ascii: "+"), UInt8(ascii: "/"), UInt8(ascii: "="): return nil
            default: break
            }
        }
        b.append(contentsOf: repeatElement(UInt8(ascii: "="), count: (4 - b.count % 4) % 4))
        self.init(base64Encoded: Data(b))
    }

    var base64URL: String {
        base64EncodedString().replacingOccurrences(of: "+", with: "-").replacingOccurrences(of: "/", with: "_").replacingOccurrences(of: "=", with: "")
    }
}
