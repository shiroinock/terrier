import SwiftUI
import TerrierKit

struct RootView: View {
    @Bindable var model: LibraryModel

    var body: some View {
        Group {
            if model.root == nil {
                NoRootView(model: model)
            } else if model.manifest == nil, model.screen != .vault {
                NoIndexView(model: model)
            } else {
                if model.screen == .items, model.isWall(model.filter) {
                    NavigationSplitView {
                        SidebarView(model: model)
                            .navigationSplitViewColumnWidth(min: 200, ideal: 232, max: 300)
                    } detail: {
                        WallView(model: model, wall: model.wall)
                    }
                } else if model.screen == .items {
                    NavigationSplitView {
                        SidebarView(model: model)
                            .navigationSplitViewColumnWidth(min: 200, ideal: 232, max: 300)
                    } content: {
                        ItemListView(model: model)
                            .navigationSplitViewColumnWidth(min: 300, ideal: 380, max: 520)
                    } detail: {
                        DetailView(model: model)
                    }
                } else {
                    // 衝突・取り込みの画面は、一覧と閲覧の 2 ペインの代わりに出す(サイドバーはそのまま)
                    NavigationSplitView {
                        SidebarView(model: model)
                            .background(Spot(name: "vault-sidebar"))
                            .navigationSplitViewColumnWidth(min: 200, ideal: 232, max: 300)
                    } detail: {
                        switch model.screen {
                        case .conflicts: ConflictsView(model: model)
                        case .vault: VaultView(vault: model.vault, root: model.root)
                        default: IngestView(model: model)
                        }
                    }
                }
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Lievre.bg)
    }
}

struct NoRootView: View {
    let model: LibraryModel

    var body: some View {
        Placeholder(icon: "folder.badge.questionmark", title: "置き場が決まっていない",
                    message: "terrier の置き場を選ぶ。環境変数 TERRIER_ROOT か、~/.config/terrier/config.toml の root でも決められる(CLI と同じ)。") {
            Button("置き場を選ぶ…") { RootPicker.run(model) }.buttonStyle(.borderedProminent)
        }
    }
}

struct NoIndexView: View {
    let model: LibraryModel

    var body: some View {
        Placeholder(icon: "externaldrive.badge.questionmark", title: "索引がまだ読めない",
                    message: model.problem ?? "index/manifest.json が見つからない。Mac で terrier index build を流す。",
                    detail: model.root?.path) {
            Button("置き場を選び直す…") { RootPicker.run(model) }
            // 保管庫は索引を使わない
            Button("保管庫を開く") { model.show(.vault) }
        }
    }
}

/// 何も表示できないときの案内。背景(Lievre の bg)の上で読める色(text・muted)を明示する。
/// 標準の ContentUnavailableView は、暗い外観で灰色の字になり、紺の背景に沈む。
struct Placeholder<Actions: View>: View {
    let icon: String
    let title: String
    let message: String
    var detail: String?
    @ViewBuilder let actions: Actions

    var body: some View {
        VStack(spacing: 12) {
            Image(systemName: icon).font(.system(size: 38)).foregroundStyle(Lievre.accent)
            Text(title).font(.title2.weight(.semibold)).foregroundStyle(Lievre.text)
            Text(message).font(.body).foregroundStyle(Lievre.muted).multilineTextAlignment(.center).frame(maxWidth: 460)
            if let detail { Text(detail).font(.caption).foregroundStyle(Lievre.subtle).textSelection(.enabled) }
            actions.padding(.top, 4)
        }
        .padding(32)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Lievre.bg)
    }
}
