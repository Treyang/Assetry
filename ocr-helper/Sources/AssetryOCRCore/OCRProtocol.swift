import Foundation

public struct OCRRequest: Codable, Equatable, Sendable {
    public let op: String
    public let path: String
    public let out: String?
    /// 常驻模式（--serve）关联 ID；单次模式可缺省，保持向后兼容。
    public let id: UInt64?
    /// embed 操作的子模式："text" | "image"；其余操作缺省为 nil。
    public let mode: String?
    /// embed(mode=text) 时待嵌入的文本；其余操作缺省为 nil。
    public let text: String?

    public init(op: String, path: String = "", out: String? = nil, id: UInt64? = nil, mode: String? = nil, text: String? = nil) {
        self.op = op
        self.path = path
        self.out = out
        self.id = id
        self.mode = mode
        self.text = text
    }

    private enum CodingKeys: String, CodingKey {
        case op, path, out, id, mode, text
    }

    public init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        self.op = try container.decode(String.self, forKey: .op)
        // ping 请求可不带 path；缺省按空串处理，与旧解码行为在有 path 时完全一致。
        self.path = try container.decodeIfPresent(String.self, forKey: .path) ?? ""
        self.out = try container.decodeIfPresent(String.self, forKey: .out)
        self.id = try container.decodeIfPresent(UInt64.self, forKey: .id)
        self.mode = try container.decodeIfPresent(String.self, forKey: .mode)
        self.text = try container.decodeIfPresent(String.self, forKey: .text)
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.container(keyedBy: CodingKeys.self)
        try container.encode(op, forKey: .op)
        try container.encode(path, forKey: .path)
        try container.encodeIfPresent(out, forKey: .out)
        try container.encodeIfPresent(id, forKey: .id)
        try container.encodeIfPresent(mode, forKey: .mode)
        try container.encodeIfPresent(text, forKey: .text)
    }
}

public enum OCRProtocol {
    public static let opOCR = "ocr"
    public static let opThumb = "thumb"
    public static let opPing = "ping"
    public static let opEmbed = "embed"
    public static let embedModeText = "text"
    public static let embedModeImage = "image"
    public static let protoVersion = 2
    public static let codeUnsupported = "unsupported"
    public static let codeDecodeFailed = "decode_failed"
    public static let codeTimeout = "timeout"
    public static let codeIO = "io"
}
