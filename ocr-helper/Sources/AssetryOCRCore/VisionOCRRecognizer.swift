import Foundation
import Vision

public struct OCRResponse: Codable, Equatable, Sendable {
    public let status: String
    public let text: String?, error: String?, code: String?, id: UInt64?, proto: Int?, pid: Int32?, vector: [Float]?, dim: Int?, modelKey: String?
    public init(status: String, text: String? = nil, error: String? = nil, code: String? = nil, id: UInt64? = nil, proto: Int? = nil, pid: Int32? = nil, vector: [Float]? = nil, dim: Int? = nil, modelKey: String? = nil) {
        self.status = status; self.text = text; self.error = error; self.code = code; self.id = id; self.proto = proto; self.pid = pid; self.vector = vector; self.dim = dim; self.modelKey = modelKey
    }
    private enum CodingKeys: String, CodingKey { case status, text, error, code, id, proto, pid, vector, dim, modelKey = "model_key" }
    public func withID(_ requestID: UInt64?) -> OCRResponse {
        OCRResponse(status: status, text: text, error: error, code: code, id: requestID, proto: proto, pid: pid, vector: vector, dim: dim, modelKey: modelKey)
    }
    public static func ready(text: String) -> OCRResponse { OCRResponse(status: "ready", text: text) }
    public static func noText() -> OCRResponse { OCRResponse(status: "no_text") }
    public static func failure(code: String, message: String) -> OCRResponse { OCRResponse(status: "error", error: message, code: code) }
    public static func embedReady(vector: [Float], modelKey: String) -> OCRResponse { OCRResponse(status: "ready", vector: vector, dim: vector.count, modelKey: modelKey) }
}

public enum VisionOCRRecognizer {
    public static func recognize(imageURL: URL) -> OCRResponse {
        if let err = OCRProtocol.checkReadableFile(imageURL, label: "图片文件") { return err }
        let req = VNRecognizeTextRequest()
        req.recognitionLevel = .accurate; req.usesLanguageCorrection = true; req.recognitionLanguages = ["zh-Hans", "en-US"]
        do { try VNImageRequestHandler(url: imageURL, options: [:]).perform([req]) }
        catch { return .failure(code: OCRProtocol.codeDecodeFailed, message: "无法解码图片（Vision 识别执行失败）：\(error.localizedDescription)") }
        let lines = (req.results ?? []).compactMap { $0.topCandidates(1).first?.string.trimmingCharacters(in: .whitespacesAndNewlines) }.filter { !$0.isEmpty }
        return lines.isEmpty ? .noText() : .ready(text: lines.joined(separator: "\n"))
    }
}
