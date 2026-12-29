// swift-tools-version: 5.9
import PackageDescription

// Mac と iPhone のアプリが共有する部分(索引の読み出し、frontmatter、置き場の解決)。
// 外部の依存は持たない(SQLite は OS のもの)。試験は `swift test`(apple/TerrierKit で)。
let package = Package(
    name: "TerrierKit",
    platforms: [.macOS(.v14), .iOS(.v17)],
    products: [.library(name: "TerrierKit", targets: ["TerrierKit"])],
    targets: [
        .target(name: "TerrierKit"),
        .testTarget(
            name: "TerrierKitTests",
            dependencies: ["TerrierKit"],
            exclude: ["Fixtures/make.sh"],
            resources: [.copy("Fixtures/library"), .copy("Fixtures/vault-vectors.json")]
        ),
    ]
)
