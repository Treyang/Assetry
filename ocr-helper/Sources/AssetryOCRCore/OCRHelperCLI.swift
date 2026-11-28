import Foundation

/// assetry-ocr-helper 的命令行协议实现（与 Go 主进程 `OCRHelper` 契约对齐）：
/// - `--check`：健康检查，输出一行 `{"status":"ready","text":"assetry-ocr-helper vision ok"}`；
/// - 无位置参数：从 stdin 读一个 `OCRRequest` JSON，向 stdout 写一行 `OCRResponse` JSON；
/// - 其它参数：用法错误。
///
/// 退出码：0 = 成功或有字以外的正常结果（no_text）、1 = 识别或输入失败、2 = 用法错误。
public enum OCRHelperCLI {
    public static let checkText = "assetry-ocr-helper vision ok"
    public static let usageMessage =
        "用法：assetry-ocr-helper [--check | 从 stdin 读取一个 OCRRequest JSON，例如 {\"op\":\"ocr\",\"path\":\"/绝对路径/a.png\"}]"

    /// 执行一次 CLI 调用，返回进程退出码。输入/输出句柄可注入，便于单测坐实真实 stdin/stdout 读写。
    @discardableResult
    public static func run(
        arguments: [String],
        input: FileHandle = .standardInput,
        output: FileHandle = .standardOutput
    ) -> Int32 {
        if arguments.contains("--check") {
            emit(.ready(text: checkText), to: output)
            return 0
        }

        guard arguments.isEmpty else {
            emit(OCRResponse(status: "error", error: "不支持的命令行参数：\(arguments.joined(separator: " "))；\(usageMessage)"), to: output)
            return 2
        }

        let requestData = input.readDataToEndOfFile()
        guard !requestData.isEmpty else {
            emit(OCRResponse(status: "error", error: "stdin 没有收到请求 JSON；\(usageMessage)"), to: output)
            return 2
        }

        let request: OCRRequest
        do {
            request = try JSONDecoder().decode(OCRRequest.self, from: requestData)
        } catch {
            emit(OCRResponse(status: "error", error: "stdin 请求不是合法的 OCRRequest JSON：\(error)"), to: output)
            return 2
        }

        let (response, exitCode) = dispatch(request)
        emit(response, to: output)
        return exitCode
    }

    /// 按 `op` 分发请求：`ocr` 走 Apple Vision，`thumb` 走 Quick Look 缩略图，未知操作返回 `unsupported`。
    public static func dispatch(_ request: OCRRequest) -> (response: OCRResponse, exitCode: Int32) {
        switch request.op {
        case OCRProtocol.opOCR:
            let path = request.path.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !path.isEmpty else {
                return (.failure(code: OCRProtocol.codeIO, message: "ocr 请求缺少图片路径"), 1)
            }
            let response = VisionOCRRecognizer.recognize(imageURL: URL(fileURLWithPath: path))
            return (response, response.status == "error" ? 1 : 0)
        case OCRProtocol.opThumb:
            let path = request.path.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !path.isEmpty else {
                return (.failure(code: OCRProtocol.codeIO, message: "thumb 请求缺少原文件路径"), 1)
            }
            let out = (request.out ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            guard !out.isEmpty else {
                return (.failure(code: OCRProtocol.codeIO, message: "thumb 请求缺少输出路径（out）"), 1)
            }
            // Go 侧传入的 out 是 `<thumbs>/<id>.jpg.tmp`；Helper 只负责写这个路径，最终改名由 Go 完成。
            let response = ThumbnailGenerator.generateJPEG(
                sourceURL: URL(fileURLWithPath: path),
                outURL: URL(fileURLWithPath: out)
            )
            return (response, response.status == "error" ? 1 : 0)
        default:
            return (.failure(code: OCRProtocol.codeUnsupported, message: "不支持的操作：\(request.op)"), 1)
        }
    }

    /// 把响应编码成一行 JSON 写到 stdout；编码失败时退回一条最小错误响应，绝不静默退出。
    public static func emit(_ response: OCRResponse, to output: FileHandle = .standardOutput) {
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.withoutEscapingSlashes]
        let data: Data
        if let encoded = try? encoder.encode(response) {
            data = encoded
        } else {
            data = Data(#"{"status":"error","error":"OCRResponse 编码失败"}"#.utf8)
        }
        output.write(data)
        output.write(Data("\n".utf8))
    }
}
