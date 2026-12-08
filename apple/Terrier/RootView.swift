import SwiftUI
import TerrierKit

struct RootView: View {
    @Bindable var model: LibraryModel

    var body: some View {
        Group {
            if model.root == nil {
                NoRootView(model: model)
            } else if model.manifest == nil {
                NoIndexView(model: model)
            } else {
                NavigationSplitView {
                    SidebarView(model: model)
                        .navigationSplitViewColumnWidth(min: 200, ideal: 232, max: 300)
                } content: {
                    ItemListView(model: model)
                        .navigationSplitViewColumnWidth(min: 300, ideal: 380, max: 520)
                } detail: {
                    DetailView(model: model)
                }
            }
        }
        .background(Lievre.bg)
    }
}

struct NoRootView: View {
    let model: LibraryModel

    var body: some View {
        ContentUnavailableView {
            Label("置き場が決まっていない", systemImage: "folder.badge.questionmark")
        } description: {
            Text("terrier の置き場を選ぶ。環境変数 TERRIER_ROOT か、~/.config/terrier/config.toml の root でも決められる(CLI と同じ)。")
        } actions: {
            Button("置き場を選ぶ…") { RootPicker.run(model) }.buttonStyle(.borderedProminent)
        }
    }
}

struct NoIndexView: View {
    let model: LibraryModel

    var body: some View {
        ContentUnavailableView {
            Label("索引がまだ読めない", systemImage: "externaldrive.badge.questionmark")
        } description: {
            Text(model.problem ?? "index/manifest.json が見つからない。Mac で terrier index build を流す。")
            if let root = model.root { Text(root.path).font(.caption).foregroundStyle(.secondary) }
        } actions: {
            Button("置き場を選び直す…") { RootPicker.run(model) }
        }
    }
}
