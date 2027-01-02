import Foundation
import ImageIO
import QuickLookThumbnailing
import UniformTypeIdentifiers

public enum ThumbnailGenerator {
    /// 256pt × 2.0 scale = 512px 长边：兼顾 Retina 卡片清晰度与 4× 更低的解码内存占用。
    public static let defaultPixelSize: CGFloat = 256, defaultScale: CGFloat = 2.0, jpegCompressionFactor: CGFloat = 0.78
    /// 严格短于 Go 侧 30s 超时，确保先由 Swift 返回结构化超时错误。
    public static let defaultTimeout: TimeInterval = 25
    private static let deviceRGB = CGColorSpaceCreateDeviceRGB(), whiteColor = CGColor(red: 1, green: 1, blue: 1, alpha: 1)
    private static let directImageIOExts: Set<String> = ["png", "jpg", "jpeg", "jpe", "jfif", "gif", "webp", "bmp", "heic", "heif", "avif", "tif", "tiff"]
    private static let commonRasterExts: Set<String> = directImageIOExts.union(["svg"])
    private static let docTrimExts: Set<String> = ["doc", "docx", "rtf", "pages", "odt"]

    public static func generateJPEG(sourceURL: URL, outURL: URL, pixelSize: CGFloat = defaultPixelSize, scale: CGFloat = defaultScale, timeout: TimeInterval = defaultTimeout) -> OCRResponse {
        if let err = OCRProtocol.checkReadableFile(sourceURL, label: "缩略图源文件") ?? checkWritableOutput(outURL) { return err }
        let ext = sourceURL.pathExtension.lowercased(), maxLongSide = max(1, Int((pixelSize * scale).rounded()))
        let image: CGImage
        if directImageIOExts.contains(ext), let fast = directImageIOThumb(for: sourceURL, maxLongSide: maxLongSide) {
            image = fast
        } else {
            switch requestRep(for: sourceURL, pixelSize: pixelSize, scale: scale, types: .thumbnail, timeout: timeout) {
            case .success(let img): image = img
            case .failure(let f1):
                if commonRasterExts.contains(ext) { return .failure(code: OCRProtocol.codeDecodeFailed, message: "无法解码图片内容生成缩略图：\(f1.reason)") }
                switch requestRep(for: sourceURL, pixelSize: pixelSize, scale: scale, types: .icon, timeout: timeout) {
                case .success(let icon): image = icon
                case .failure(let f2): return failureResponse(attempts: [f1, f2], timeout: timeout)
                }
            }
        }
        let trimmed = docTrimExts.contains(ext) ? (trimUniformMargins(image) ?? image) : image
        guard let data = jpegData(from: trimmed, maxLongSide: maxLongSide) else { return .failure(code: OCRProtocol.codeDecodeFailed, message: "缩略图编码 JPEG 失败：\(sourceURL.path)") }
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

    /// 对 Quick Look 返回的文档页缩略图裁掉四周多余的纯白/透明边距，保留微小呼吸边距，避免卡片内缩成细条。
    private static func trimUniformMargins(_ img: CGImage) -> CGImage? {
        let w = img.width, h = img.height
        guard w >= 40, h >= 40 else { return nil }
        guard let ctx = CGContext(data: nil, width: w, height: h, bitsPerComponent: 8, bytesPerRow: w * 4, space: deviceRGB, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue) else { return nil }
        ctx.setFillColor(whiteColor)
        ctx.fill(CGRect(x: 0, y: 0, width: w, height: h))
        ctx.draw(img, in: CGRect(x: 0, y: 0, width: w, height: h))
        guard let ptr = ctx.data?.assumingMemoryBound(to: UInt8.self) else { return nil }
        let stride = w * 4
        let isInk = { (x: Int, y: Int) -> Bool in
            let i = y * stride + x * 4
            return ptr[i] < 245 || ptr[i + 1] < 245 || ptr[i + 2] < 245
        }
        var minX = w, maxX = -1, minY = h, maxY = -1
        for y in 0..<h {
            for x in 0..<w where isInk(x, y) {
                if x < minX { minX = x }
                if x > maxX { maxX = x }
                if y < minY { minY = y }
                if y > maxY { maxY = y }
            }
        }
        guard maxX > minX, maxY > minY else { return nil }
        let pad = max(4, Int(Double(min(maxX - minX, maxY - minY)) * 0.02))
        let x0 = max(0, minX - pad), y0 = max(0, minY - pad)
        let x1 = min(w - 1, maxX + pad), y1 = min(h - 1, maxY + pad)
        let cw = x1 - x0 + 1, ch = y1 - y0 + 1
        // 若裁剪量极小则保留原图
        guard cw < Int(Double(w) * 0.94) || ch < Int(Double(h) * 0.94) else { return nil }
        return img.cropping(to: CGRect(x: x0, y: y0, width: cw, height: ch))
    }

    private static func directImageIOThumb(for url: URL, maxLongSide: Int) -> CGImage? {
        guard let src = CGImageSourceCreateWithURL(url as CFURL, [kCGImageSourceShouldCache: false] as CFDictionary) else { return nil }
        let opts: [CFString: Any] = [kCGImageSourceCreateThumbnailFromImageAlways: true, kCGImageSourceCreateThumbnailWithTransform: true, kCGImageSourceShouldCacheImmediately: true, kCGImageSourceThumbnailMaxPixelSize: maxLongSide]
        return CGImageSourceCreateThumbnailAtIndex(src, 0, opts as CFDictionary)
    }

    private static func jpegData(from image: CGImage, maxLongSide: Int) -> Data? {
        let prepared = prepareForJPEG(image, maxLongSide: maxLongSide) ?? image
        let out = NSMutableData()
        guard let dest = CGImageDestinationCreateWithData(out, UTType.jpeg.identifier as CFString, 1, nil) else { return nil }
        CGImageDestinationAddImage(dest, prepared, [kCGImageDestinationLossyCompressionQuality: jpegCompressionFactor] as CFDictionary)
        return CGImageDestinationFinalize(dest) ? out as Data : nil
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
