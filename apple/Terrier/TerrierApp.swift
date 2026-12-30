import AppKit
import SwiftUI
import TerrierKit

/// 入口。試験(XCTest)はこのアプリの中で流れるので、そのときは本物の画面を立てない
/// (立てると、窓が前に出て、設定にある本物の置き場を読みに行く)。
@main
enum Entry {
    /// XCTest が、試験を流すアプリに渡す環境変数
    static func isTestHost(env: [String: String]) -> Bool {
        ["XCTestConfigurationFilePath", "XCTestBundlePath", "XCTestSessionIdentifier"].contains { env[$0] != nil }
    }

    static let isTestHost = isTestHost(env: ProcessInfo.processInfo.environment)

    /// 人の置き場の決め方(環境変数・設定ファイル・前に選んだ場所)。試験の中では空にして、試験が渡し忘れても、
    /// 本物の置き場を開かないようにする
    static var userEnvironment: [String: String] { isTestHost ? [:] : ProcessInfo.processInfo.environment }
    static var userConfigFile: URL? {
        isTestHost ? nil : RootResolver.defaultConfigFile(env: ProcessInfo.processInfo.environment, home: FileManager.default.homeDirectoryForCurrentUser)
    }
    /// 渡した資料の写しなど、置き場の外に持つ状態の場所(CLI と同じ)
    static var userStateDir: URL {
        isTestHost ? FileManager.default.temporaryDirectory.appendingPathComponent("terrier-test-host-state-\(ProcessInfo.processInfo.processIdentifier)")
            : TelemetryConfig.stateDir(env: ProcessInfo.processInfo.environment, home: FileManager.default.homeDirectoryForCurrentUser)
    }
    static var userDefaults: UserDefaults { isTestHost ? UserDefaults(suiteName: "terrier-test-host-\(UUID().uuidString)")! : .standard }

    @MainActor
    static func main() {
        guard isTestHost else { return TerrierApp.main() }
        // 窓も Dock のアイコンも出さず、試験が流れる間だけ動く
        let app = NSApplication.shared
        app.setActivationPolicy(.prohibited)
        app.run()
    }
}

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
