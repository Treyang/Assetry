import Foundation
import Vision

/// 输出给 Go 主进程的标准 JSON 协议结构（与 Go 侧 `internal/core/ocr_bridge.go` 的 `OCRHelperResult` 一一对应）。
/// 成功只带 `status` 与 `text`；失败带 `status=error`、`code` 与中文 `error`。
public struct OCRResponse: Codable, Equatable, Sendable {
    public let status: String // "ready" | "no_text" | "error"
    public let text: String?
    public let error: String?
    public let code: String? // unsupported | decode_failed | timeout | io

    public init(status: String, text: String? = nil, error: String? = nil, code: String? = nil) {
        self.status = status
        self.text = text
        self.error = error
        self.code = code
    }

    /// 识别到文字。
    public static func ready(text: String) -> OCRResponse {
        OCRResponse(status: "ready", text: text)
    }

    /// 图片可解码但没有任何文字。
    public static func noText() -> OCRResponse {
        OCRResponse(status: "no_text")
    }

    /// 失败响应：必须带错误码与中文说明，绝不返回假正文。
    public static func failure(code: String, message: String) -> OCRResponse {
        OCRResponse(status: "error", error: message, code: code)
    }
}

/// 封装 macOS 原生 Apple Vision 文字识别能力（中英混排、零网络、零额外模型下载）。
public enum VisionOCRRecognizer {
    /// 读取指定本地图片并执行 accurate 模式中英文混排识别。
    public static func recognize(imageURL: URL) -> OCRResponse {
        if let ioFailure = checkReadableImageFile(at: imageURL) {
            return ioFailure
        }

        let request = VNRecognizeTextRequest()
        request.recognitionLevel = .accurate
        request.usesLanguageCorrection = true
        request.recognitionLanguages = ["zh-Hans", "en-US"]

        let handler = VNImageRequestHandler(url: imageURL, options: [:])
        do {
            try handler.perform([request])
        } catch {
            // Vision 无法解码（空文件、损坏数据、非图片字节或不支持的编码）统一算 decode_failed。
            return .failure(
                code: OCRProtocol.codeDecodeFailed,
                message: "无法解码图片（Vision 识别执行失败）：\(error.localizedDescription)"
            )
        }

        let observations = request.results ?? []
        let lines: [String] = observations.compactMap { obs in
            obs.topCandidates(1).first?.string.trimmingCharacters(in: .whitespacesAndNewlines)
        }.filter { !$0.isEmpty }

        if lines.isEmpty {
            return .noText()
        }
        return .ready(text: lines.joined(separator: "\n"))
    }

    /// 文件不存在、不是普通文件或没有读权限 → `io`；可以读则返回 nil，交给 Vision 解码。
    private static func checkReadableImageFile(at imageURL: URL) -> OCRResponse? {
        var isDirectory: ObjCBool = false
        guard FileManager.default.fileExists(atPath: imageURL.path, isDirectory: &isDirectory) else {
            return .failure(code: OCRProtocol.codeIO, message: "图片文件不存在：\(imageURL.path)")
        }
        guard !isDirectory.boolValue else {
            return .failure(code: OCRProtocol.codeIO, message: "图片路径是目录而不是文件：\(imageURL.path)")
        }
        guard FileManager.default.isReadableFile(atPath: imageURL.path) else {
            return .failure(code: OCRProtocol.codeIO, message: "图片文件不可读：\(imageURL.path)")
        }
        return nil
    }
}
