import AppKit
import SwiftUI

@main
struct TerrierApp: App {
    @State private var model = LibraryModel()

    var body: some Scene {
        WindowGroup {
            RootView(model: model)
                .frame(minWidth: 960, minHeight: 560)
                .task { model.start() }
        }
        .commands {
            CommandGroup(after: .newItem) {
                Button("置き場を選ぶ…") { RootPicker.run(model) }
                    .keyboardShortcut("o", modifiers: [.command, .shift])
            }
        }
    }
}

enum RootPicker {
    @MainActor
    static func run(_ model: LibraryModel) {
        let p = NSOpenPanel()
        p.canChooseDirectories = true
        p.canChooseFiles = false
        p.allowsMultipleSelection = false
        p.prompt = "選ぶ"
        p.message = "terrier の置き場(index/ と items/ があるフォルダ)を選ぶ"
        if p.runModal() == .OK, let url = p.url { Task { await model.choose(root: url) } }
    }
}
