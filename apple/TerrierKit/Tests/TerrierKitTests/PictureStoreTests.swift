import CoreGraphics
import Foundation
import ImageIO
import UniformTypeIdentifiers
import XCTest
@testable import TerrierKit

/// 偽の X の画像サーバー。本物とは通信しない
final class FakePictureServer: URLProtocol {
    struct Answer { var status = 200; var body = Data(); var redirect: URL?; var delay: TimeInterval = 0; var error: URLError.Code? }
    nonisolated(unsafe) static var answers: [String: Answer] = [:]
    nonisolated(unsafe) static var asked: [URLRequest] = []
    static let lock = NSLock()

    static func reset() { lock.withLock { answers = [:]; asked = [] } }
    static var count: Int { lock.withLock { asked.count } }

    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func stopLoading() {}
    override func startLoading() {
        let url = request.url!
        let a = Self.lock.withLock { () -> Answer in Self.asked.append(request); return Self.answers[url.absoluteString] ?? Answer(status: 404) }
        if a.delay > 0 { Thread.sleep(forTimeInterval: a.delay) }
        if let e = a.error { client?.urlProtocol(self, didFailWithError: URLError(e)); return }
        if let to = a.redirect {
            let r = HTTPURLResponse(url: url, statusCode: 302, httpVersion: nil, headerFields: ["Location": to.absoluteString])!
            client?.urlProtocol(self, wasRedirectedTo: URLRequest(url: to), redirectResponse: r)
            // 付いて行かないときは、飛び先を示す答えのまま終わる
            client?.urlProtocol(self, didReceive: r, cacheStoragePolicy: .notAllowed)
            client?.urlProtocolDidFinishLoading(self)
            return
        }
        client?.urlProtocol(self, didReceive: HTTPURLResponse(url: url, statusCode: a.status, httpVersion: nil, headerFields: nil)!, cacheStoragePolicy: .notAllowed)
        client?.urlProtocol(self, didLoad: a.body)
        client?.urlProtocolDidFinishLoading(self)
    }
}

final class PictureStoreTests: XCTestCase {
    var dir: URL!
    let item = "01jfa2n4w8k3m5q7r9s1t2v6xz"
    let other = "01jfa2n4w8k3m5q7r9s1t2v6y0"
    let url = URL(string: "https://pbs.twimg.com/media/a.jpg")!

    override func setUp() {
        dir = FileManager.default.temporaryDirectory.appendingPathComponent("terrier-pic-\(UUID().uuidString)")
        FakePictureServer.reset()
    }

    override func tearDown() { try? FileManager.default.removeItem(at: dir) }

    func store(limit: Int = 1 << 30, parallel: Int = 6, retryAfter: TimeInterval = 600) -> PictureStore {
        let c = PictureStore.configuration()
        c.protocolClasses = [FakePictureServer.self]
        return PictureStore(dir: dir, session: URLSession(configuration: c), limit: limit, parallel: parallel, retryAfter: retryAfter)
    }

    func image(_ w: Int, _ h: Int) -> Data {
        let ctx = CGContext(data: nil, width: w, height: h, bitsPerComponent: 8, bytesPerRow: 0, space: CGColorSpaceCreateDeviceRGB(),
                            bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)!
        let out = NSMutableData()
        let d = CGImageDestinationCreateWithData(out, UTType.png.identifier as CFString, 1, nil)!
        CGImageDestinationAddImage(d, ctx.makeImage()!, nil)
        CGImageDestinationFinalize(d)
        return out as Data
    }

    func fails(_ s: PictureStore, _ item: String, _ url: URL, _ want: PictureStore.Failure, line: UInt = #line) async {
        do { _ = try await s.picture(itemID: item, url: url); XCTFail("通った", line: line) } catch { XCTAssertEqual(error as? PictureStore.Failure, want, line: line) }
    }

    func testFetchesOnceShrinksAndRemembersTheSize() async throws {
        FakePictureServer.answers[url.absoluteString] = .init(body: image(2400, 1200))
        let s = store()
        let before = await s.cached(itemID: item, url: url)
        XCTAssertNil(before)
        let p = try await s.picture(itemID: item, url: url)
        XCTAssertEqual([p.width, p.height], [1200, 600])
        XCTAssertEqual(p.file.deletingLastPathComponent().lastPathComponent, item, "CLI が資料ごとに消せる")
        _ = try await s.picture(itemID: item, url: url)
        XCTAssertEqual(FakePictureServer.count, 1)
        XCTAssertNil(FakePictureServer.asked[0].value(forHTTPHeaderField: "Cookie"))
        // 開き直しても、通信せずに大きさが分かる
        let again = await store().cached(itemID: item, url: url)
        XCTAssertEqual(again?.file.lastPathComponent, p.file.lastPathComponent)
        XCTAssertEqual(again?.aspect, 2)
    }

    func testSamePictureAtTheSameTimeIsAskedOnce() async throws {
        FakePictureServer.answers[url.absoluteString] = .init(body: image(40, 40), delay: 0.2)
        let s = store()
        async let a = s.picture(itemID: item, url: url)
        async let b = s.picture(itemID: item, url: url)
        let (x, y) = try await (a, b)
        XCTAssertEqual(x, y)
        XCTAssertEqual(FakePictureServer.count, 1)
    }

    func testOnlyThePictureServerOfX() async {
        let s = store()
        for u in ["https://example.com/a.jpg", "http://pbs.twimg.com/a.jpg", "https://twimg.com.example.com/a.jpg", "https://u@pbs.twimg.com/a.jpg", "file:///etc/hosts"] {
            await fails(s, item, URL(string: u)!, .notAllowed)
        }
        await fails(s, "../../外", url, .notAllowed)
        XCTAssertEqual(FakePictureServer.count, 0, "通信しない")
        // 外へ飛ばされたら、付いて行かない
        FakePictureServer.answers[url.absoluteString] = .init(redirect: URL(string: "https://example.com/x.jpg")!)
        do { _ = try await s.picture(itemID: item, url: url); XCTFail("通った") } catch {}
        XCTAssertFalse(FakePictureServer.asked.contains { $0.url?.host == "example.com" })
    }

    func testFailureIsNotAskedAgainForAWhile() async {
        let s = store()
        await fails(s, item, url, .badResponse(404))
        await fails(s, item, url, .recentlyFailed)
        XCTAssertEqual(FakePictureServer.count, 1)
        FakePictureServer.answers[url.absoluteString] = .init(body: Data("画像でない".utf8))
        await fails(store(), item, url, .notAnImage)
        XCTAssertFalse(FileManager.default.fileExists(atPath: dir.appendingPathComponent(item).path))
    }

    func testAPictureNobodyWaitsForAnyMoreIsNotAsked() async throws {
        let urls = (0..<2).map { URL(string: "https://pbs.twimg.com/media/\($0).jpg")! }
        FakePictureServer.answers[urls[0].absoluteString] = .init(body: image(40, 40), delay: 0.4)
        FakePictureServer.answers[urls[1].absoluteString] = .init(body: image(40, 40))
        let s = store(parallel: 1)
        let first = Task { try await s.picture(itemID: item, url: urls[0]) }
        try await Task.sleep(for: .milliseconds(100))
        let passed = Task { try await s.picture(itemID: item, url: urls[1]) }
        try await Task.sleep(for: .milliseconds(100))
        passed.cancel()
        _ = try await first.value
        do { _ = try await passed.value; XCTFail("通った") } catch { XCTAssertTrue(error is CancellationError, "\(error)") }
        XCTAssertEqual(FakePictureServer.count, 1, "通り過ぎた画像は聞かない")
        // やめたものは失敗ではない。また見えたら、すぐ取る
        _ = try await s.picture(itemID: item, url: urls[1])
        XCTAssertEqual(FakePictureServer.count, 2)
    }

    func testOneOfTwoWaitersLeaving() async throws {
        FakePictureServer.answers[url.absoluteString] = .init(body: image(40, 40), delay: 0.3)
        let s = store()
        let a = Task { try await s.picture(itemID: item, url: url) }, b = Task { try await s.picture(itemID: item, url: url) }
        try await Task.sleep(for: .milliseconds(100))
        a.cancel()
        let p = try await b.value
        XCTAssertEqual(p.width, 40)
        XCTAssertEqual(FakePictureServer.count, 1)
    }

    func testADroppedConnectionIsTriedAgainSoon() async throws {
        FakePictureServer.answers[url.absoluteString] = .init(error: .notConnectedToInternet)
        let s = store()
        do { _ = try await s.picture(itemID: item, url: url); XCTFail("通った") } catch {}
        await fails(s, item, url, .recentlyFailed)
        FakePictureServer.answers[url.absoluteString] = .init(body: image(40, 40))
        try await Task.sleep(for: .seconds(5.1))
        _ = try await s.picture(itemID: item, url: url)
    }

    func testPicturesOfAPostThatIsGoneAreDeleted() async throws {
        let b = URL(string: "https://pbs.twimg.com/media/b.jpg")!
        for u in [url, b] { FakePictureServer.answers[u.absoluteString] = .init(body: image(40, 20)) }
        let s = store()
        let gone = try await s.picture(itemID: item, url: url), kept = try await s.picture(itemID: other, url: b)
        await s.keep(only: [other: [b]])
        XCTAssertFalse(FileManager.default.fileExists(atPath: gone.file.deletingLastPathComponent().path))
        XCTAssertTrue(FileManager.default.fileExists(atPath: kept.file.path))
        await fails(s, item, url, .removed)
        // CLI がフォルダごと消したものは、手元に無いと分かる
        try FileManager.default.removeItem(at: kept.file.deletingLastPathComponent())
        let c = await s.cached(itemID: other, url: b)
        XCTAssertNil(c)
    }

    func testAPostThatGoesWhileFetchingLeavesNothing() async throws {
        FakePictureServer.answers[url.absoluteString] = .init(body: image(40, 40), delay: 0.4)
        let s = store()
        let t = Task { try await s.picture(itemID: item, url: url) }
        try await Task.sleep(for: .milliseconds(150))
        await s.keep(only: [:])
        do { _ = try await t.value; XCTFail("通った") } catch { XCTAssertEqual(error as? PictureStore.Failure, .removed) }
        XCTAssertFalse(FileManager.default.fileExists(atPath: dir.appendingPathComponent(item).path))
    }

    func testOldestGoesWhenOverTheLimit() async throws {
        let urls = (0..<4).map { URL(string: "https://pbs.twimg.com/media/\($0).jpg")! }
        for u in urls { FakePictureServer.answers[u.absoluteString] = .init(body: image(300, 300)) }
        let first = try await store().picture(itemID: item, url: urls[0])
        let one = try XCTUnwrap(FileManager.default.attributesOfItem(atPath: first.file.path)[.size] as? Int)
        try FileManager.default.setAttributes([.modificationDate: Date(timeIntervalSinceNow: -3600)], ofItemAtPath: first.file.path)
        let s = store(limit: one * 3 + one / 2)
        for u in urls.dropFirst() { _ = try await s.picture(itemID: item, url: u) }
        XCTAssertFalse(FileManager.default.fileExists(atPath: first.file.path), "いちばん長く見ていないもの")
        let left = await s.bytes
        XCTAssertLessThanOrEqual(left, one * 3 + one / 2)
        let last = await s.cached(itemID: item, url: urls[3])
        XCTAssertNotNil(last)
        // 前より小さい上限で開いたら、取らなくても減らす
        let small = await store(limit: one + one / 2).bytes
        XCTAssertLessThanOrEqual(small, one + one / 2)
    }
}
