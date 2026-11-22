// swift-tools-version: 6.0
// astudio SwiftPM 清单：保持零未批外部依赖，后续引入第三方包须先经用户确认。

import PackageDescription

let package = Package(
    name: "astudio",
    platforms: [
        .macOS(.v15)
    ],
    products: [
        .library(
            name: "AStudioCore",
            targets: ["AStudioCore"]
        ),
        .executable(
            name: "AStudio",
            targets: ["AStudio"]
        )
    ],
    targets: [
        .target(
            name: "AStudioCore",
            path: "Sources/AStudioCore"
        ),
        .executableTarget(
            name: "AStudio",
            dependencies: ["AStudioCore"],
            path: "Sources/AStudio"
        ),
        .testTarget(
            name: "AStudioTests",
            dependencies: ["AStudioCore"],
            path: "Tests/AStudioTests"
        )
    ]
)
