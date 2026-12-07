import Foundation

public enum OCRHelperCLI {
    public static let checkText = "assetry-ocr-helper vision ok"
    public static let usageMessage =
        "用法：assetry-ocr-helper [--check | 从 stdin 读取一个 OCRRequest JSON，例如 {\"op\":\"ocr\",\"path\":\"/绝对路径/a.png\"}]"

    @discardableResult
    public static func run(arguments: [String], input: FileHandle = .standardInput, output: FileHandle = .standardOutput) -> Int32 {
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

    public static func dispatch(_ request: OCRRequest) -> (response: OCRResponse, exitCode: Int32) {
        let path = request.path.trimmingCharacters(in: .whitespacesAndNewlines)
        switch request.op {
        case OCRProtocol.opOCR:
            guard !path.isEmpty else { return (.failure(code: OCRProtocol.codeIO, message: "ocr 请求缺少图片路径"), 1) }
            let resp = VisionOCRRecognizer.recognize(imageURL: URL(fileURLWithPath: path))
            return (resp, resp.status == "error" ? 1 : 0)
        case OCRProtocol.opThumb:
            guard !path.isEmpty else { return (.failure(code: OCRProtocol.codeIO, message: "thumb 请求缺少原文件路径"), 1) }
            let out = (request.out ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            guard !out.isEmpty else { return (.failure(code: OCRProtocol.codeIO, message: "thumb 请求缺少输出路径（out）"), 1) }
            let resp = ThumbnailGenerator.generateJPEG(sourceURL: URL(fileURLWithPath: path), outURL: URL(fileURLWithPath: out))
            return (resp, resp.status == "error" ? 1 : 0)
        default:
            return (.failure(code: OCRProtocol.codeUnsupported, message: "不支持的操作：\(request.op)"), 1)
        }
    }

    public static func emit(_ response: OCRResponse, to output: FileHandle = .standardOutput) {
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.withoutEscapingSlashes]
        let data = (try? encoder.encode(response)) ?? Data(#"{"status":"error","error":"OCRResponse 编码失败"}"#.utf8)
        output.write(data)
        output.write(Data("\n".utf8))
    }
}
