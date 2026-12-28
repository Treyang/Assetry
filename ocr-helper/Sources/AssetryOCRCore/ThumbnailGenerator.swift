import AppKit
import Foundation
import QuickLookThumbnailing

public enum ThumbnailGenerator {
    /// 256pt × 2.0 scale = 512px 长边：兼顾 Retina 卡片清晰度与 4× 更低的解码内存占用。
    public static let defaultPixelSize: CGFloat = 256, defaultScale: CGFloat = 2.0, jpegCompressionFactor: CGFloat = 0.78
    /// 严格短于 Go 侧 30s 超时，确保先由 Swift 返回结构化超时错误。
    public static let defaultTimeout: TimeInterval = 25
    private static let deviceRGB = CGColorSpaceCreateDeviceRGB()
    private static let commonRasterExts: Set<String> = ["png", "jpg", "jpeg", "jpe", "jfif", "gif", "webp", "bmp", "heic", "heif", "avif", "svg"]

    public static func generateJPEG(sourceURL: URL, outURL: URL, pixelSize: CGFloat = defaultPixelSize, scale: CGFloat = defaultScale, timeout: TimeInterval = defaultTimeout) -> OCRResponse {
        if let err = OCRProtocol.checkReadableFile(sourceURL, label: "缩略图源文件") ?? checkWritableOutput(outURL) { return err }
        let image: CGImage
        switch requestRep(for: sourceURL, pixelSize: pixelSize, scale: scale, types: .thumbnail, timeout: timeout) {
        case .success(let img): image = img
        case .failure(let f1):
            if commonRasterExts.contains(sourceURL.pathExtension.lowercased()) { return .failure(code: OCRProtocol.codeDecodeFailed, message: "无法解码图片内容生成缩略图：\(f1.reason)") }
            switch requestRep(for: sourceURL, pixelSize: pixelSize, scale: scale, types: .icon, timeout: timeout) {
            case .success(let icon): image = icon
            case .failure(let f2): return failureResponse(attempts: [f1, f2], timeout: timeout)
            }
        }
        let maxLongSide = max(1, Int((pixelSize * scale).rounded()))
        guard let data = jpegData(from: image, maxLongSide: maxLongSide) else { return .failure(code: OCRProtocol.codeDecodeFailed, message: "缩略图编码 JPEG 失败：\(sourceURL.path)") }
        do { try data.write(to: outURL, options: .atomic); return .ready(text: "") }
        catch { return .failure(code: OCRProtocol.codeIO, message: "写入缩略图失败：\(error.localizedDescription)") }
    }

    private enum RepResult { case success(CGImage), failure(Failure) }
    private enum Failure {
        case timeout(TimeInterval), generator(NSError?)
        var isTimeout: Bool { if case .timeout = self { return true }; return false }
        var reason: String {
            switch self {
            case .timeout(let s): return "Quick Look 在 \(Int(s)) 秒内超时"
            case .generator(let e): return e.map { "Quick Look 报错（\($0.domain) \($0.code)）：\($0.localizedDescription)" } ?? "Quick Look 未返回缩略图"
            }
        }
    }

    private static func requestRep(for url: URL, pixelSize: CGFloat, scale: CGFloat, types: QLThumbnailGenerator.Request.RepresentationTypes, timeout: TimeInterval) -> RepResult {
        let req = QLThumbnailGenerator.Request(fileAt: url, size: CGSize(width: pixelSize, height: pixelSize), scale: scale, representationTypes: types)
        let box = ResultBox(), sem = DispatchSemaphore(value: 0)
        QLThumbnailGenerator.shared.generateBestRepresentation(for: req) { rep, err in box.store(rep, err); sem.signal() }
        guard sem.wait(timeout: .now() + timeout) == .success else { QLThumbnailGenerator.shared.cancel(req); return .failure(.timeout(timeout)) }
        let out = box.snapshot()
        if let err = out.error { return .failure(.generator(err)) }
        return out.rep.map { .success($0.cgImage) } ?? .failure(.generator(nil))
    }

    private static func failureResponse(attempts: [Failure], timeout: TimeInterval) -> OCRResponse {
        let reasons = attempts.map(\.reason).joined(separator: "；")
        if attempts.contains(where: \.isTimeout) { return .failure(code: OCRProtocol.codeTimeout, message: "生成缩略图超时（\(Int(timeout)) 秒）：\(reasons)") }
        let codes = attempts.map(failureCode(for:))
        let code = [OCRProtocol.codeIO, OCRProtocol.codeDecodeFailed, OCRProtocol.codeUnsupported].first(where: codes.contains) ?? OCRProtocol.codeDecodeFailed
        return .failure(code: code, message: "生成缩略图失败：\(reasons)")
    }

    private static func failureCode(for f: Failure) -> String {
        switch f {
        case .timeout: return OCRProtocol.codeTimeout
        case .generator(let e):
            guard let e else { return OCRProtocol.codeDecodeFailed }
            if e.domain == QLThumbnailErrorDomain, let c = QLThumbnailError.Code(rawValue: e.code) {
                if c == .requestCancelled { return OCRProtocol.codeTimeout }
                return [.requestInvalid, .noCachedThumbnail, .noCloudThumbnail].contains(c) ? OCRProtocol.codeUnsupported : OCRProtocol.codeDecodeFailed
            }
            return (e.domain == NSCocoaErrorDomain && [NSFileReadNoSuchFileError, NSFileReadNoPermissionError, NSFileReadUnknownError].contains(e.code)) ? OCRProtocol.codeIO : OCRProtocol.codeDecodeFailed
        }
    }

    private static func checkWritableOutput(_ outURL: URL) -> OCRResponse? {
        var isDir: ObjCBool = false
        if FileManager.default.fileExists(atPath: outURL.path, isDirectory: &isDir), isDir.boolValue { return .failure(code: OCRProtocol.codeIO, message: "缩略图输出路径是目录：\(outURL.path)") }
        let parent = outURL.deletingLastPathComponent(); var pDir: ObjCBool = false
        return (FileManager.default.fileExists(atPath: parent.path, isDirectory: &pDir) && pDir.boolValue) ? nil : .failure(code: OCRProtocol.codeIO, message: "缩略图输出目录不存在：\(parent.path)")
    }

    private static func jpegData(from image: CGImage, maxLongSide: Int) -> Data? {
        let prepared = prepareForJPEG(image, maxLongSide: maxLongSide) ?? image
        return NSBitmapImageRep(cgImage: prepared).representation(using: .jpeg, properties: [.compressionFactor: jpegCompressionFactor])
    }

    /// 必要时单次绘制完成等比缩放到 maxLongSide 以内，并将透明通道铺白底。
    private static func prepareForJPEG(_ img: CGImage, maxLongSide: Int) -> CGImage? {
        let w = img.width, h = img.height
        guard w > 0, h > 0 else { return nil }
        let a = img.alphaInfo
        let hasAlpha = !(a == .none || a == .noneSkipFirst || a == .noneSkipLast)
        let longSide = max(w, h)
        let needsResize = maxLongSide > 0 && longSide > maxLongSide
        if !hasAlpha && !needsResize { return nil }

        let targetW: Int
        let targetH: Int
        if needsResize {
            let ratio = Double(maxLongSide) / Double(longSide)
            targetW = max(1, Int((Double(w) * ratio).rounded()))
            targetH = max(1, Int((Double(h) * ratio).rounded()))
        } else {
            targetW = w
            targetH = h
        }
        guard let ctx = CGContext(data: nil, width: targetW, height: targetH, bitsPerComponent: 8, bytesPerRow: 0, space: deviceRGB, bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue) else { return nil }
        ctx.interpolationQuality = .high
        let r = CGRect(x: 0, y: 0, width: targetW, height: targetH)
        ctx.setFillColor(CGColor(red: 1, green: 1, blue: 1, alpha: 1))
        ctx.fill(r)
        ctx.draw(img, in: r)
        return ctx.makeImage()
    }
}

private final class ResultBox: @unchecked Sendable {
    private let lock = NSLock(); private var rep: QLThumbnailRepresentation?, error: NSError?
    func store(_ r: QLThumbnailRepresentation?, _ e: Error?) { lock.lock(); defer { lock.unlock() }; rep = r; error = e as NSError? }
    func snapshot() -> (rep: QLThumbnailRepresentation?, error: NSError?) { lock.lock(); defer { lock.unlock() }; return (rep, error) }
}
