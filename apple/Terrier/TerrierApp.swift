import AppKit
import SwiftUI
import TerrierKit

@main
struct TerrierApp: App {
    @NSApplicationDelegateAdaptor(TerminationFlusher.self) private var terminationFlusher
    @State private var model: LibraryModel

    init() {
        // ログ・トレース: OTLP の JSON をファイルに書く(README の「ログ」)。環境変数は TERRIER_LOG_* と OTEL_EXPORTER_OTLP_*
        let env = ProcessInfo.processInfo.environment
        let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "dev"
        let tel = Telemetry(config: .fromEnvironment(version: version, env: env, home: FileManager.default.homeDirectoryForCurrentUser))
        Telemetry.bootstrap(tel)
        tel.log(.info, "app launched", ["os.version": .string(ProcessInfo.processInfo.operatingSystemVersionString)])
        _model = State(initialValue: LibraryModel())
    }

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

/// 終了のとき 1 回だけ、送り先に未送信の記録を送る(窓の数に左右されない)
final class TerminationFlusher: NSObject, NSApplicationDelegate {
    func applicationWillTerminate(_ notification: Notification) {
        Telemetry.shared.log(.info, "app terminating")
        Telemetry.shared.flushBlocking()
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
