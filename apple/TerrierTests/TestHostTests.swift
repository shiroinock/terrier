import AppKit
import XCTest
@testable import Terrier

/// 試験を流すアプリが、本物の画面を立てていないこと(窓を前に出さない・設定にある本物の置き場を読まない)。
@MainActor
final class TestHostTests: XCTestCase {
    func testHostDoesNotStartTheApp() {
        XCTAssertTrue(Entry.isTestHost(env: ProcessInfo.processInfo.environment))
        // TerrierApp が立つと、SwiftUI が delegate を付ける
        XCTAssertNil(NSApplication.shared.delegate)
        XCTAssertEqual(NSApplication.shared.activationPolicy(), .prohibited)
        XCTAssertFalse(NSApplication.shared.windows.contains { $0.isVisible })
    }

    /// 置き場を渡し忘れた試験も、人の置き場を開かない(書き出した絵に、本物の資料が写らない)
    func testAModelWithoutARootFindsNone() {
        XCTAssertFalse(Entry.userStateDir.path.hasPrefix(FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".local").path))
        XCTAssertNil(LibraryModel(cacheDir: FileManager.default.temporaryDirectory.appendingPathComponent("terrier-none-\(UUID().uuidString)")).root)
        XCTAssertTrue(Entry.userEnvironment.isEmpty)
        XCTAssertNil(Entry.userConfigFile)
    }

    func testNormalLaunchIsNotATestHost() {
        XCTAssertFalse(Entry.isTestHost(env: ["HOME": "/Users/me", "TERRIER_ROOT": "/tmp/x"]))
    }
}
