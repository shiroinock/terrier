import Foundation
import Observation
import TerrierKit

/// 選んでいる資料 1 件の、ファイルの中身と編集の状態。
/// ファイルの読み書きはメインの外で行う(iCloud で落とされているファイルは、読むのに待たされる)。
@MainActor
@Observable
final class ItemEditor {
    enum Notice: Equatable {
        case saved
        case merged
        case conflict(copy: String)
        case failed(String)
    }

    private(set) var itemID: String?
    private(set) var path: String?
    /// 読み込んだときの値(「元」)。保存のときの 3 方向マージの元になる
    private(set) var base: EditableItem?
    var draft: EditableItem?
    private(set) var isEditing = false
    private(set) var isLoading = false
    private(set) var isSaving = false
    private(set) var loadError: String?
    var notice: Notice?

    var isDirty: Bool { isEditing && draft != nil && draft != base }

    /// 別の資料を選んだ。編集中の値は捨てる(未保存のときは、呼ぶ側で止める)
    func select(root: URL?, item: Item?) async {
        itemID = item?.id
        path = item?.path
        base = nil; draft = nil; isEditing = false; loadError = nil; notice = nil
        guard let root, let item else { isLoading = false; return }
        isLoading = true
        let p = item.path
        let result = await Task.detached(priority: .userInitiated) { () -> Result<EditableItem, Error> in
            Result { try ItemStore.load(root: root, path: p) }
        }.value
        guard itemID == item.id else { return }   // 読んでいる間に別の資料が選ばれた
        isLoading = false
        switch result {
        case .success(let e): base = e
        case .failure(let e): loadError = "\(e)"
        }
    }

    func beginEdit() {
        guard let base else { return }
        draft = base
        isEditing = true
        notice = nil
    }

    func cancelEdit() {
        draft = nil
        isEditing = false
    }

    /// 保存する。成功したら、保存後のファイルを読み直して「元」にする。
    @discardableResult
    func save(root: URL?, edited: EditableItem? = nil) async -> SaveOutcome? {
        guard let root, let path, let base, let mine = edited ?? draft, !isSaving else { return nil }
        isSaving = true
        defer { isSaving = false }
        let id = itemID
        let result = await Task.detached(priority: .userInitiated) { () -> Result<(SaveOutcome, EditableItem), Error> in
            Result {
                let outcome = try ItemStore.save(root: root, path: path, base: base, mine: mine)
                return (outcome, try ItemStore.load(root: root, path: path))
            }
        }.value
        guard itemID == id else { return nil }
        let tel = Telemetry.shared
        switch result {
        case .success(let (outcome, fresh)):
            tel.log(.info, "item saved", ["item.id": .string(id ?? ""), "outcome": .string(Self.name(of: outcome))])
            self.base = fresh
            draft = nil
            isEditing = false
            switch outcome {
            case .unchanged: notice = nil
            case .saved(let merged): notice = merged ? .merged : .saved
            case .savedWithConflict(let copy): notice = .conflict(copy: copy)
            }
            return outcome
        case .failure(let e):
            tel.log(.warn, "item save failed", ["item.id": .string(id ?? "")], error: e)
            notice = .failed("\(e)")
            return nil
        }
    }

    private static func name(of o: SaveOutcome) -> String {
        switch o {
        case .unchanged: return "unchanged"
        case .saved(let merged): return merged ? "merged" : "saved"
        case .savedWithConflict: return "conflict"
        }
    }

    /// 視聴済み・未視聴の切り替え(動画だけ)。`watch` の項目だけを書く。
    func setWatch(root: URL?, to state: String) async -> SaveOutcome? {
        guard var e = base else { return nil }
        e.watchState = state
        return await save(root: root, edited: e)
    }

    /// 状態(受信箱・アーカイブ)の切り替え。
    func setStatus(root: URL?, to status: String) async -> SaveOutcome? {
        guard var e = base else { return nil }
        e.status = status
        return await save(root: root, edited: e)
    }
}
