import AppKit
import Foundation
import QuickLookThumbnailing
import UniformTypeIdentifiers

public enum ThumbnailGenerator {
    public static let defaultPixelSize: CGFloat = 512
    public static let defaultScale: CGFloat = 2.0
    public static let jpegCompressionFactor: CGFloat = 0.85
    /// Quick Look 渲染超时：严格短于 Go 侧缩略图请求超时（30 秒），确保超时先由 Swift 返回结构化错误而非被 Go 强杀槽位。
    public static let defaultTimeout: TimeInterval = 25

    public static func generateJPEG(
        sourceURL: URL, outURL: URL,
        pixelSize: CGFloat = defaultPixelSize, scale: CGFloat = defaultScale, timeout: TimeInterval = defaultTimeout
    ) -> OCRResponse {
        if let ioFailure = checkReadableSourceFile(sourceURL) ?? checkWritableOutput(outURL) {
            return ioFailure
        }
        let image: CGImage
        switch requestRepresentation(for: sourceURL, pixelSize: pixelSize, scale: scale, representationTypes: .thumbnail, timeout: timeout) {
        case .success(let cgImage):
            image = cgImage
        case .failure(let thumbFailure):
            if isCommonRasterImage(sourceURL) {
                return .failure(code: OCRProtocol.codeDecodeFailed, message: "无法解码图片内容生成缩略图（\(sourceURL.path)）：\(thumbFailure.reason)")
            }
            switch requestRepresentation(for: sourceURL, pixelSize: pixelSize, scale: scale, representationTypes: .icon, timeout: timeout) {
            case .success(let iconImage): image = iconImage
            case .failure(let iconFailure): return failureResponse(attempts: [thumbFailure, iconFailure], timeout: timeout)
            }
        }
        guard let data = jpegData(from: image) else {
            return .failure(code: OCRProtocol.codeDecodeFailed, message: "缩略图编码 JPEG 失败：\(sourceURL.path)")
        }
        do {
            try data.write(to: outURL, options: .atomic)
        } catch {
            return .failure(code: OCRProtocol.codeIO, message: "写入缩略图失败（\(outURL.path)）：\(error.localizedDescription)")
        }
        return .ready(text: "")
    }

    private enum RepresentationResult { case success(CGImage), failure(ThumbnailFailure) }

    private enum ThumbnailFailure {
        case timeout(TimeInterval)
        case generator(NSError?)

        var isTimeout: Bool {
            if case .timeout = self { return true }
            return false
        }
        var reason: String {
            switch self {
            case .timeout(let s): return "Quick Look 在 \(Int(s)) 秒内没有返回缩略图"
            case .generator(let e):
                guard let e else { return "Quick Look 没有返回缩略图，也没有给出错误" }
                return "Quick Look 报错（\(e.domain) \(e.code)）：\(e.localizedDescription)"
            }
        }
    }

    private static func requestRepresentation(
        for sourceURL: URL, pixelSize: CGFloat, scale: CGFloat,
        representationTypes: QLThumbnailGenerator.Request.RepresentationTypes, timeout: TimeInterval
    ) -> RepresentationResult {
        let request = QLThumbnailGenerator.Request(
            fileAt: sourceURL, size: CGSize(width: pixelSize, height: pixelSize), scale: scale, representationTypes: representationTypes
        )
        let box = ThumbnailResultBox()
        let semaphore = DispatchSemaphore(value: 0)
        QLThumbnailGenerator.shared.generateBestRepresentation(for: request) { rep, err in
            box.store(representation: rep, error: err)
            semaphore.signal()
        }
        guard semaphore.wait(timeout: .now() + timeout) == .success else {
            QLThumbnailGenerator.shared.cancel(request)
            return .failure(.timeout(timeout))
        }
        let outcome = box.snapshot()
        if let err = outcome.error { return .failure(.generator(err)) }
        guard let cgImage = outcome.representation?.cgImage else { return .failure(.generator(nil)) }
        return .success(cgImage)
    }

    private static func failureResponse(attempts: [ThumbnailFailure], timeout: TimeInterval) -> OCRResponse {
        let reasons = attempts.map(\.reason).joined(separator: "；")
        if attempts.contains(where: \.isTimeout) {
            return .failure(code: OCRProtocol.codeTimeout, message: "生成缩略图超时（内部上限 \(Int(timeout)) 秒）：\(reasons)")
        }
        let codes = attempts.map(failureCode(for:))
        let code = [OCRProtocol.codeIO, OCRProtocol.codeDecodeFailed, OCRProtocol.codeUnsupported].first(where: codes.contains) ?? OCRProtocol.codeDecodeFailed
        return .failure(code: code, message: "生成缩略图失败：\(reasons)")
    }

    private static func failureCode(for failure: ThumbnailFailure) -> String {
        switch failure {
        case .timeout: return OCRProtocol.codeTimeout
        case .generator(let error):
            guard let error else { return OCRProtocol.codeDecodeFailed }
            if error.domain == QLThumbnailErrorDomain, let c = QLThumbnailError.Code(rawValue: error.code) {
                switch c {
                case .requestInvalid, .noCachedThumbnail, .noCloudThumbnail: return OCRProtocol.codeUnsupported
                case .requestCancelled: return OCRProtocol.codeTimeout
                default: return OCRProtocol.codeDecodeFailed
                }
            }
            if error.domain == NSCocoaErrorDomain && [NSFileReadNoSuchFileError, NSFileReadNoPermissionError, NSFileReadUnknownError].contains(error.code) {
                return OCRProtocol.codeIO
            }
            return OCRProtocol.codeDecodeFailed
        }
    }

    private static func checkReadableSourceFile(_ sourceURL: URL) -> OCRResponse? {
        var isDir: ObjCBool = false
        guard FileManager.default.fileExists(atPath: sourceURL.path, isDirectory: &isDir) else {
            return .failure(code: OCRProtocol.codeIO, message: "缩略图源文件不存在：\(sourceURL.path)")
        }
        guard !isDir.boolValue else {
            return .failure(code: OCRProtocol.codeIO, message: "缩略图源路径是目录而不是文件：\(sourceURL.path)")
        }
        guard FileManager.default.isReadableFile(atPath: sourceURL.path) else {
            return .failure(code: OCRProtocol.codeIO, message: "缩略图源文件不可读：\(sourceURL.path)")
        }
        return nil
    }

    private static func checkWritableOutput(_ outURL: URL) -> OCRResponse? {
        var isDir: ObjCBool = false
        if FileManager.default.fileExists(atPath: outURL.path, isDirectory: &isDir), isDir.boolValue {
            return .failure(code: OCRProtocol.codeIO, message: "缩略图输出路径是目录而不是文件：\(outURL.path)")
        }
        let parent = outURL.deletingLastPathComponent()
        var parentIsDir: ObjCBool = false
        guard FileManager.default.fileExists(atPath: parent.path, isDirectory: &parentIsDir), parentIsDir.boolValue else {
            return .failure(code: OCRProtocol.codeIO, message: "缩略图输出目录不存在：\(parent.path)")
        }
        return nil
    }

    private static func jpegData(from image: CGImage) -> Data? {
        NSBitmapImageRep(cgImage: flattenAlphaToWhite(image) ?? image)
            .representation(using: .jpeg, properties: [.compressionFactor: jpegCompressionFactor])
    }

    private static func flattenAlphaToWhite(_ image: CGImage) -> CGImage? {
        let a = image.alphaInfo
        if a == .none || a == .noneSkipFirst || a == .noneSkipLast || image.width <= 0 || image.height <= 0 {
            return nil
        }
        guard let ctx = CGContext(
            data: nil, width: image.width, height: image.height, bitsPerComponent: 8, bytesPerRow: 0,
            space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue
        ) else { return nil }
        let rect = CGRect(x: 0, y: 0, width: image.width, height: image.height)
        ctx.setFillColor(CGColor(red: 1, green: 1, blue: 1, alpha: 1))
        ctx.fill(rect)
        ctx.draw(image, in: rect)
        return ctx.makeImage()
    }

    /// 只有浏览器常见位图（png/jpg/gif/webp/heic/avif/svg 等）的缩略图失败才判定为内容损坏并拒绝图标兜底，
    /// 避免坏图被系统图标冒充成功（既有单测守卫）；psd/tif/相机 raw/exr/jxl/tga 等图像格式
    /// 在 Quick Look 无缩略图生成器时与 Pond 空降原生兜底一致，回退系统图标而非整卡无图。
    private static func isCommonRasterImage(_ url: URL) -> Bool {
        switch url.pathExtension.lowercased() {
        case "png", "jpg", "jpeg", "jpe", "jfif", "gif", "webp", "bmp", "heic", "heif", "avif", "svg": return true
        default: return false
        }
    }
}

private final class ThumbnailResultBox: @unchecked Sendable {
    private let lock = NSLock()
    private var representation: QLThumbnailRepresentation?
    private var error: NSError?

    func store(representation: QLThumbnailRepresentation?, error: Error?) {
        lock.lock()
        defer { lock.unlock() }
        self.representation = representation
        self.error = error as NSError?
    }

    func snapshot() -> (representation: QLThumbnailRepresentation?, error: NSError?) {
        lock.lock()
        defer { lock.unlock() }
        return (representation, error)
    }
}
