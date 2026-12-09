import Foundation
import Vision

public struct OCRResponse: Codable, Equatable, Sendable {
    public let status: String
    public let text: String?
    public let error: String?
    public let code: String?
    /// 常驻模式关联 ID；单次模式恒为 nil 且编码时省略，不影响旧契约字段。
    public let id: UInt64?
    /// 仅握手行携带：协议版本（proto=2）。
    public let proto: Int?
    /// 仅握手行携带：进程 pid，便于 Go 侧核验复用同进程。
    public let pid: Int32?

    public init(status: String, text: String? = nil, error: String? = nil, code: String? = nil, id: UInt64? = nil, proto: Int? = nil, pid: Int32? = nil) {
        self.status = status
        self.text = text
        self.error = error
        self.code = code
        self.id = id
        self.proto = proto
        self.pid = pid
    }

    /// 回带常驻请求关联 ID，其余字段原样保留。
    public func withID(_ requestID: UInt64?) -> OCRResponse {
        OCRResponse(status: status, text: text, error: error, code: code, id: requestID, proto: proto, pid: pid)
    }

    public static func ready(text: String) -> OCRResponse { OCRResponse(status: "ready", text: text) }
    public static func noText() -> OCRResponse { OCRResponse(status: "no_text") }
    public static func failure(code: String, message: String) -> OCRResponse {
        OCRResponse(status: "error", error: message, code: code)
    }
}

public enum VisionOCRRecognizer {
    public static func recognize(imageURL: URL) -> OCRResponse {
        if let ioFailure = checkReadableImageFile(at: imageURL) { return ioFailure }
        let request = VNRecognizeTextRequest()
        request.recognitionLevel = .accurate
        request.usesLanguageCorrection = true
        request.recognitionLanguages = ["zh-Hans", "en-US"]
        do {
            try VNImageRequestHandler(url: imageURL, options: [:]).perform([request])
        } catch {
            return .failure(code: OCRProtocol.codeDecodeFailed, message: "无法解码图片（Vision 识别执行失败）：\(error.localizedDescription)")
        }
        let lines = (request.results ?? [])
            .compactMap { $0.topCandidates(1).first?.string.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty }
        return lines.isEmpty ? .noText() : .ready(text: lines.joined(separator: "\n"))
    }

    private static func checkReadableImageFile(at imageURL: URL) -> OCRResponse? {
        var isDir: ObjCBool = false
        guard FileManager.default.fileExists(atPath: imageURL.path, isDirectory: &isDir) else {
            return .failure(code: OCRProtocol.codeIO, message: "图片文件不存在：\(imageURL.path)")
        }
        guard !isDir.boolValue else {
            return .failure(code: OCRProtocol.codeIO, message: "图片路径是目录而不是文件：\(imageURL.path)")
        }
        guard FileManager.default.isReadableFile(atPath: imageURL.path) else {
            return .failure(code: OCRProtocol.codeIO, message: "图片文件不可读：\(imageURL.path)")
        }
        return nil
    }
}
