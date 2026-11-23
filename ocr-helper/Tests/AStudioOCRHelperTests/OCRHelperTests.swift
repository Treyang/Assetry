import AppKit
import AStudioOCRCore
import Foundation
import Testing

/// 生成一张包含清晰文字的真实 PNG 临时图，端到端验证 Apple Vision OCR 识别能力。
@Test("Apple Vision OCR Helper 能识别本地 PNG 图片里的文字")
func recognizesRealRenderedTextImage() throws {
    let tempDir = FileManager.default.temporaryDirectory
        .appendingPathComponent("astudio-ocr-test-\(UUID().uuidString)", isDirectory: true)
    try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: tempDir) }

    let pngURL = tempDir.appendingPathComponent("sample.png")
    let size = NSSize(width: 640, height: 180)
    let rep = try #require(
        NSBitmapImageRep(
            bitmapDataPlanes: nil,
            pixelsWide: Int(size.width),
            pixelsHigh: Int(size.height),
            bitsPerSample: 8,
            samplesPerPixel: 4,
            hasAlpha: true,
            isPlanar: false,
            colorSpaceName: .calibratedRGB,
            bytesPerRow: 0,
            bitsPerPixel: 0
        )
    )

    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
    NSColor.white.setFill()
    NSRect(origin: .zero, size: size).fill()

    let attrs: [NSAttributedString.Key: Any] = [
        .font: NSFont.boldSystemFont(ofSize: 48),
        .foregroundColor: NSColor.black
    ]
    NSAttributedString(string: "ASTUDIO 2026", attributes: attrs).draw(at: NSPoint(x: 80, y: 60))
    NSGraphicsContext.restoreGraphicsState()

    let pngData = try #require(rep.representation(using: .png, properties: [:]))
    try pngData.write(to: pngURL)

    let result = VisionOCRRecognizer.recognize(imageURL: pngURL)
    #expect(result.status == "ready")
    let recognized = (result.text ?? "").uppercased()
    #expect(recognized.contains("ASTUDIO") || recognized.contains("2026"))
}

@Test("缺失图片路径返回清晰 error 而不崩溃")
func missingImageReturnsError() {
    let missing = URL(fileURLWithPath: "/tmp/astudio-definitely-missing-\(UUID().uuidString).png")
    let result = VisionOCRRecognizer.recognize(imageURL: missing)
    #expect(result.status == "error")
    #expect(result.error != nil)
}
