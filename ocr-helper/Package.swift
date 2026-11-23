// swift-tools-version: 6.0
// astudio 小型独立 Apple Vision OCR Helper：仅负责端侧图片文字识别，供 Go (mygo) 主进程按需调度。

import PackageDescription

let package = Package(
    name: "astudio-ocr-helper",
    platforms: [
        .macOS(.v15)
    ],
    products: [
        .library(
            name: "AStudioOCRCore",
            targets: ["AStudioOCRCore"]
        ),
        .executable(
            name: "astudio-ocr-helper",
            targets: ["AStudioOCRHelper"]
        )
    ],
    targets: [
        .target(
            name: "AStudioOCRCore",
            path: "Sources/AStudioOCRCore"
        ),
        .executableTarget(
            name: "AStudioOCRHelper",
            dependencies: ["AStudioOCRCore"],
            path: "Sources/AStudioOCRHelper"
        ),
        .testTarget(
            name: "AStudioOCRHelperTests",
            dependencies: ["AStudioOCRCore"],
            path: "Tests/AStudioOCRHelperTests"
        )
    ]
)
