// swift-tools-version: 6.0
// assetry 小型独立 Apple Vision OCR Helper：仅负责端侧图片文字识别，供 Go (mygo) 主进程按需调度。

import PackageDescription

let package = Package(
    name: "assetry-ocr-helper",
    platforms: [
        .macOS(.v15)
    ],
    products: [
        .library(
            name: "AssetryOCRCore",
            targets: ["AssetryOCRCore"]
        ),
        .executable(
            name: "assetry-ocr-helper",
            targets: ["AssetryOCRHelper"]
        )
    ],
    targets: [
        .target(
            name: "AssetryOCRCore",
            path: "Sources/AssetryOCRCore"
        ),
        .executableTarget(
            name: "AssetryOCRHelper",
            dependencies: ["AssetryOCRCore"],
            path: "Sources/AssetryOCRHelper"
        ),
        .testTarget(
            name: "AssetryOCRHelperTests",
            dependencies: ["AssetryOCRCore"],
            path: "Tests/AssetryOCRHelperTests"
        )
    ]
)
