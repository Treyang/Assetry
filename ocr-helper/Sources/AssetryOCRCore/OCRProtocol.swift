import Foundation

public struct OCRRequest: Codable, Equatable, Sendable {
    public let op: String, path: String
    public let out: String?, id: UInt64?, mode: String?, text: String?
    public init(op: String, path: String = "", out: String? = nil, id: UInt64? = nil, mode: String? = nil, text: String? = nil) {
        self.op = op; self.path = path; self.out = out; self.id = id; self.mode = mode; self.text = text
    }
    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        op = try c.decode(String.self, forKey: .op); path = try c.decodeIfPresent(String.self, forKey: .path) ?? ""
        out = try c.decodeIfPresent(String.self, forKey: .out); id = try c.decodeIfPresent(UInt64.self, forKey: .id)
        mode = try c.decodeIfPresent(String.self, forKey: .mode); text = try c.decodeIfPresent(String.self, forKey: .text)
    }
}

public enum OCRProtocol {
    public static let opOCR = "ocr", opThumb = "thumb", opPing = "ping", opEmbed = "embed"
    public static let embedModeText = "text", embedModeImage = "image", protoVersion = 2
    public static let codeUnsupported = "unsupported", codeDecodeFailed = "decode_failed", codeTimeout = "timeout", codeIO = "io"
    static func checkReadableFile(_ url: URL, label: String) -> OCRResponse? {
        var isDir: ObjCBool = false
        guard FileManager.default.fileExists(atPath: url.path, isDirectory: &isDir) else { return .failure(code: codeIO, message: "\(label)不存在：\(url.path)") }
        guard !isDir.boolValue else { return .failure(code: codeIO, message: "\(label)路径是目录而不是文件：\(url.path)") }
        return FileManager.default.isReadableFile(atPath: url.path) ? nil : .failure(code: codeIO, message: "\(label)不可读：\(url.path)")
    }
}
