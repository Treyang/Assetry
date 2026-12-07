import AppKit
import Foundation
import QuickLookThumbnailing
import UniformTypeIdentifiers

/// 用 macOS 原生 Quick Look 缩略图能力把任意可预览文件渲染成 JPEG。
/// 与 `VisionOCRRecognizer.recognize` 一致是同步阻塞调用：内部把异步 API 桥接到
/// `DispatchSemaphore`，并带超时保护，绝不无限挂起。
public enum ThumbnailGenerator {
    /// 请求尺寸（pt）；scale 2.0 下实际像素约 1024×1024，覆盖卡面与检查器展示尺寸。
    public static let defaultPixelSize: CGFloat = 512
    public static let defaultScale: CGFloat = 2.0
    /// 与 Go 侧 `thumb` 落盘格式对齐的 JPEG 质量。
    public static let jpegCompressionFactor: CGFloat = 0.85
    /// 内部等待上限，明显短于 Go 侧 30 s 任务超时，保证 Helper 先返回结构化错误而不是被强杀。
    public static let defaultTimeout: TimeInterval = 10

    /// 为 `sourceURL` 生成缩略图 JPEG 并写入 `outURL`（Go 侧传入 `<thumbs>/<id>.jpg.tmp`，改名由 Go 负责）。
    ///
    /// 失败码沿用协议：路径不可读/不可写 → `io`；内容生成失败 → `decode_failed`；
    /// Quick Look 明确表示没有可用表示 → `unsupported`；内部等待超时 → `timeout`。
    public static func generateJPEG(
        sourceURL: URL,
        outURL: URL,
        pixelSize: CGFloat = defaultPixelSize,
        scale: CGFloat = defaultScale,
        timeout: TimeInterval = defaultTimeout
    ) -> OCRResponse {
        if let ioFailure = checkReadableSourceFile(sourceURL) {
            return ioFailure
        }
        if let ioFailure = checkWritableOutput(outURL) {
            return ioFailure
        }

        let thumbnailResult = requestRepresentation(
            for: sourceURL,
            pixelSize: pixelSize,
            scale: scale,
            representationTypes: .thumbnail,
            timeout: timeout
        )

        let image: CGImage
        switch thumbnailResult {
        case .success(let cgImage):
            image = cgImage
        case .failure(let thumbnailFailure):
            // 图片文件拿不到内容缩略图只可能是解码失败：立刻失败返回，绝不白等 10s 拉图标再丢弃。
            if isImageFile(sourceURL) {
                return .failure(
                    code: OCRProtocol.codeDecodeFailed,
                    message: "无法解码图片内容生成缩略图（\(sourceURL.path)）：\(thumbnailFailure.reason)"
                )
            }
            // 非图片文件拿不到内容缩略图时按契约回退系统类型图标。
            let iconResult = requestRepresentation(
                for: sourceURL,
                pixelSize: pixelSize,
                scale: scale,
                representationTypes: .icon,
                timeout: timeout
            )
            switch iconResult {
            case .success(let iconImage):
                image = iconImage
            case .failure(let iconFailure):
                return failureResponse(attempts: [thumbnailFailure, iconFailure], timeout: timeout)
            }
        }

        guard let jpegData = jpegData(from: image) else {
            return .failure(
                code: OCRProtocol.codeDecodeFailed,
                message: "缩略图编码 JPEG 失败：\(sourceURL.path)"
            )
        }
        do {
            try jpegData.write(to: outURL, options: .atomic)
        } catch {
            return .failure(
                code: OCRProtocol.codeIO,
                message: "写入缩略图失败（\(outURL.path)）：\(error.localizedDescription)"
            )
        }
        return .ready(text: "")
    }

    // MARK: - Quick Look 异步桥接

    /// Quick Look 的一次请求结果。`CGImage` 在等待信号量之后才被读取，跨线程只经 `ThumbnailResultBox` 串行存取。
    private enum RepresentationResult {
        case success(CGImage)
        case failure(ThumbnailFailure)
    }

    private enum ThumbnailFailure {
        /// 内部等待超过上限。
        case timeout(TimeInterval)
        /// Quick Look 报错；nil 表示既没有表示也没有错误。
        case generator(NSError?)

        var isTimeout: Bool {
            if case .timeout = self {
                return true
            }
            return false
        }

        var reason: String {
            switch self {
            case .timeout(let seconds):
                return "Quick Look 在 \(Int(seconds)) 秒内没有返回缩略图"
            case .generator(let error):
                guard let error else {
                    return "Quick Look 没有返回缩略图，也没有给出错误"
                }
                return "Quick Look 报错（\(error.domain) \(error.code)）：\(error.localizedDescription)"
            }
        }
    }

    private static func requestRepresentation(
        for sourceURL: URL,
        pixelSize: CGFloat,
        scale: CGFloat,
        representationTypes: QLThumbnailGenerator.Request.RepresentationTypes,
        timeout: TimeInterval
    ) -> RepresentationResult {
        let request = QLThumbnailGenerator.Request(
            fileAt: sourceURL,
            size: CGSize(width: pixelSize, height: pixelSize),
            scale: scale,
            representationTypes: representationTypes
        )
        let box = ThumbnailResultBox()
        let semaphore = DispatchSemaphore(value: 0)
        QLThumbnailGenerator.shared.generateBestRepresentation(for: request) { representation, error in
            box.store(representation: representation, error: error)
            semaphore.signal()
        }

        guard semaphore.wait(timeout: .now() + timeout) == .success else {
            // 超时后撤销请求，避免后台继续占用 Quick Look 资源；迟到的回调只会写进已无人读取的 box。
            QLThumbnailGenerator.shared.cancel(request)
            return .failure(.timeout(timeout))
        }

        let outcome = box.snapshot()
        if let error = outcome.error {
            return .failure(.generator(error))
        }
        guard let cgImage = outcome.representation?.cgImage else {
            return .failure(.generator(nil))
        }
        return .success(cgImage)
    }

    // MARK: - 失败分类

    private static func failureResponse(attempts: [ThumbnailFailure], timeout: TimeInterval) -> OCRResponse {
        let reasons = attempts.map(\.reason).joined(separator: "；")
        if attempts.contains(where: \.isTimeout) {
            return .failure(
                code: OCRProtocol.codeTimeout,
                message: "生成缩略图超时（内部上限 \(Int(timeout)) 秒）：\(reasons)"
            )
        }

        let codes = attempts.map(failureCode(for:))
        let code: String
        if codes.contains(OCRProtocol.codeIO) {
            code = OCRProtocol.codeIO
        } else if codes.contains(OCRProtocol.codeDecodeFailed) {
            code = OCRProtocol.codeDecodeFailed
        } else if codes.contains(OCRProtocol.codeUnsupported) {
            code = OCRProtocol.codeUnsupported
        } else {
            code = OCRProtocol.codeDecodeFailed
        }
        return .failure(code: code, message: "生成缩略图失败：\(reasons)")
    }

    private static func failureCode(for failure: ThumbnailFailure) -> String {
        switch failure {
        case .timeout:
            return OCRProtocol.codeTimeout
        case .generator(let error):
            guard let error else {
                return OCRProtocol.codeDecodeFailed
            }
            if error.domain == QLThumbnailErrorDomain,
               let thumbnailCode = QLThumbnailError.Code(rawValue: error.code) {
                switch thumbnailCode {
                case .requestInvalid, .noCachedThumbnail, .noCloudThumbnail:
                    return OCRProtocol.codeUnsupported
                case .requestCancelled:
                    return OCRProtocol.codeTimeout
                case .generationFailed, .savingToURLFailed:
                    return OCRProtocol.codeDecodeFailed
                @unknown default:
                    return OCRProtocol.codeDecodeFailed
                }
            }
            if error.domain == NSCocoaErrorDomain {
                switch error.code {
                case NSFileReadNoSuchFileError, NSFileReadNoPermissionError, NSFileReadUnknownError:
                    return OCRProtocol.codeIO
                default:
                    break
                }
            }
            return OCRProtocol.codeDecodeFailed
        }
    }

    // MARK: - 输入输出检查

    /// 文件不存在、是目录或没有读权限 → `io`；通过则返回 nil，交给 Quick Look 生成。
    private static func checkReadableSourceFile(_ sourceURL: URL) -> OCRResponse? {
        var isDirectory: ObjCBool = false
        guard FileManager.default.fileExists(atPath: sourceURL.path, isDirectory: &isDirectory) else {
            return .failure(code: OCRProtocol.codeIO, message: "缩略图源文件不存在：\(sourceURL.path)")
        }
        guard !isDirectory.boolValue else {
            return .failure(code: OCRProtocol.codeIO, message: "缩略图源路径是目录而不是文件：\(sourceURL.path)")
        }
        guard FileManager.default.isReadableFile(atPath: sourceURL.path) else {
            return .failure(code: OCRProtocol.codeIO, message: "缩略图源文件不可读：\(sourceURL.path)")
        }
        return nil
    }

    /// 输出路径本身是目录或所在目录不存在 → `io`，在生成前就失败，避免白跑一次 Quick Look。
    private static func checkWritableOutput(_ outURL: URL) -> OCRResponse? {
        var isDirectory: ObjCBool = false
        if FileManager.default.fileExists(atPath: outURL.path, isDirectory: &isDirectory), isDirectory.boolValue {
            return .failure(code: OCRProtocol.codeIO, message: "缩略图输出路径是目录而不是文件：\(outURL.path)")
        }
        let parent = outURL.deletingLastPathComponent()
        var parentIsDirectory: ObjCBool = false
        guard FileManager.default.fileExists(atPath: parent.path, isDirectory: &parentIsDirectory),
              parentIsDirectory.boolValue else {
            return .failure(code: OCRProtocol.codeIO, message: "缩略图输出目录不存在：\(parent.path)")
        }
        return nil
    }

    // MARK: - 编码与类型判定

    private static func jpegData(from image: CGImage) -> Data? {
        let flattened = flattenAlphaToWhite(image) ?? image
        let bitmap = NSBitmapImageRep(cgImage: flattened)
        return bitmap.representation(using: .jpeg, properties: [.compressionFactor: jpegCompressionFactor])
    }

    /// 含透明通道的 PNG/WebP 转 JPEG 前先铺白底，防止透明区域被编码成黑块。
    private static func flattenAlphaToWhite(_ image: CGImage) -> CGImage? {
        let alpha = image.alphaInfo
        if alpha == .none || alpha == .noneSkipFirst || alpha == .noneSkipLast {
            return nil
        }
        let width = image.width
        let height = image.height
        guard width > 0, height > 0 else { return nil }
        guard let ctx = CGContext(
            data: nil,
            width: width,
            height: height,
            bitsPerComponent: 8,
            bytesPerRow: 0,
            space: CGColorSpaceCreateDeviceRGB(),
            bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue
        ) else {
            return nil
        }
        ctx.setFillColor(CGColor(red: 1, green: 1, blue: 1, alpha: 1))
        ctx.fill(CGRect(x: 0, y: 0, width: width, height: height))
        ctx.draw(image, in: CGRect(x: 0, y: 0, width: width, height: height))
        return ctx.makeImage()
    }

    /// 扩展名按系统 UTType 判定是否属于图片；图片内容必须来自真实解码，不能用图标兜底。
    private static func isImageFile(_ url: URL) -> Bool {
        guard let type = UTType(filenameExtension: url.pathExtension) else {
            return false
        }
        return type.conforms(to: .image)
    }
}

/// Quick Look 回调在自身队列触发；用锁把结果安全交给等待中的调用线程。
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