import AppKit
import Foundation
import Testing
@testable import AssetryOCRCore

@Suite(.serialized)
struct ThumbnailSizeTests {
    @Test("默认缩略图目标长边为 512px（256pt × 2.0）且大图输出严格不超过 512px")
    func defaultThumbnailMaxLongSideIs512px() throws {
        #expect(ThumbnailGenerator.defaultPixelSize == 256)
        #expect(ThumbnailGenerator.defaultScale == 2.0)
        #expect(Int((ThumbnailGenerator.defaultPixelSize * ThumbnailGenerator.defaultScale).rounded()) == 512)

        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("assetry-thumb-512-test-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: dir) }

        // 生成一张 2048×1536 的大幅源图，验证生成的缩略图长边不超过 512px 且体积紧凑。
        let srcURL = dir.appendingPathComponent("large-2048x1536.png")
        let outURL = dir.appendingPathComponent("thumb-512.jpg")
        let width = 2048, height = 1536
        let rep = try #require(NSBitmapImageRep(
            bitmapDataPlanes: nil,
            pixelsWide: width,
            pixelsHigh: height,
            bitsPerSample: 8,
            samplesPerPixel: 4,
            hasAlpha: true,
            isPlanar: false,
            colorSpaceName: .deviceRGB,
            bytesPerRow: 0,
            bitsPerPixel: 0
        ))
        NSGraphicsContext.saveGraphicsState()
        NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
        NSColor(calibratedRed: 0.16, green: 0.42, blue: 0.72, alpha: 1.0).setFill()
        NSRect(x: 0, y: 0, width: width, height: height).fill()
        NSColor(calibratedRed: 0.95, green: 0.65, blue: 0.20, alpha: 1.0).setFill()
        NSRect(x: 240, y: 240, width: 1568, height: 1056).fill()
        NSGraphicsContext.restoreGraphicsState()

        let pngData = try #require(rep.representation(using: .png, properties: [:]))
        try pngData.write(to: srcURL)

        let resp = ThumbnailGenerator.generateJPEG(sourceURL: srcURL, outURL: outURL)
        #expect(resp.status == "ready")

        let jpegData = try Data(contentsOf: outURL)
        #expect(jpegData.prefix(2) == Data([0xFF, 0xD8]))
        let decoded = try #require(NSBitmapImageRep(data: jpegData))
        let maxDim = max(decoded.pixelsWide, decoded.pixelsHigh)
        #expect(maxDim > 0 && maxDim <= 512, "512px 卡片缩略图长边应 <= 512px，实际 \(decoded.pixelsWide)×\(decoded.pixelsHigh)")
        #expect(jpegData.count < 128 * 1024, "512px 缩略图体积应保持紧凑，实际 \(jpegData.count) 字节")
    }
}
