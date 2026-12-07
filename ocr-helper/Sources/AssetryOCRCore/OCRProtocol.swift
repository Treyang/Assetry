import Foundation

public struct OCRRequest: Codable, Equatable, Sendable {
    public let op: String
    public let path: String
    public let out: String?

    public init(op: String, path: String, out: String? = nil) {
        self.op = op
        self.path = path
        self.out = out
    }
}

public enum OCRProtocol {
    public static let opOCR = "ocr"
    public static let opThumb = "thumb"
    public static let codeUnsupported = "unsupported"
    public static let codeDecodeFailed = "decode_failed"
    public static let codeTimeout = "timeout"
    public static let codeIO = "io"
}
