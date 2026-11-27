import Foundation

/// 与 Go 侧 `internal/core/ocr_protocol.go` 一一对应的请求协议。
/// 请求经 stdin 传入一个 JSON 对象；字段名锁定后不得改动。
public struct OCRRequest: Codable, Equatable, Sendable {
    public let op: String   // "ocr" | "thumb"（thumb 留给 S5）
    public let path: String
    public let out: String? // thumb 输出路径，ocr 不用

    public init(op: String, path: String, out: String? = nil) {
        self.op = op
        self.path = path
        self.out = out
    }
}

/// OCR 操作名与错误码常量，避免 Go/Swift 两边拼写漂移。
public enum OCRProtocol {
    public static let opOCR = "ocr"
    public static let opThumb = "thumb"

    public static let codeUnsupported = "unsupported"
    public static let codeDecodeFailed = "decode_failed"
    public static let codeTimeout = "timeout"
    public static let codeIO = "io"
}
