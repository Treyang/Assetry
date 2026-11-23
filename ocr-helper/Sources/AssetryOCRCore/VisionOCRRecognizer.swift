import Foundation
import Vision

/// 输出给 Go 主进程的标准 JSON 协议结构。
public struct OCRResponse: Codable, Equatable, Sendable {
    public let status: String // "ready" | "no_text" | "error"
    public let text: String?
    public let error: String?

    public init(status: String, text: String? = nil, error: String? = nil) {
        self.status = status
        self.text = text
        self.error = error
    }
}

/// 封装 macOS 原生 Apple Vision 文字识别能力（中英混排、零网络、零额外模型下载）。
public enum VisionOCRRecognizer {
    /// 读取指定本地图片并执行 accurate 模式中英文混排识别。
    public static func recognize(imageURL: URL) -> OCRResponse {
        guard FileManager.default.fileExists(atPath: imageURL.path) else {
            return OCRResponse(status: "error", error: "图片文件不存在：\(imageURL.path)")
        }

        let request = VNRecognizeTextRequest()
        request.recognitionLevel = .accurate
        request.usesLanguageCorrection = true
        request.recognitionLanguages = ["zh-Hans", "en-US"]

        let handler = VNImageRequestHandler(url: imageURL, options: [:])
        do {
            try handler.perform([request])
        } catch {
            return OCRResponse(status: "error", error: "Vision 识别执行失败：\(error.localizedDescription)")
        }

        let observations = request.results ?? []
        let lines: [String] = observations.compactMap { obs in
            obs.topCandidates(1).first?.string.trimmingCharacters(in: .whitespacesAndNewlines)
        }.filter { !$0.isEmpty }

        if lines.isEmpty {
            return OCRResponse(status: "no_text", text: nil, error: nil)
        }
        return OCRResponse(status: "ready", text: lines.joined(separator: "\n"), error: nil)
    }
}
