import Foundation

public enum OCRHelperCLI {
    public static let checkText = "assetry-ocr-helper vision ok"
    public static let usageMessage = "用法：assetry-ocr-helper [--check | --serve | 从 stdin 读取一个 OCRRequest JSON]"
    public static let maxServeLineBytes = 4 * 1024 * 1024

    @discardableResult
    public static func run(arguments: [String], input: FileHandle = .standardInput, output: FileHandle = .standardOutput) -> Int32 {
        if arguments.contains("--check") { emit(.ready(text: checkText), to: output); return 0 }
        if arguments.contains("--serve") {
            guard arguments == ["--serve"] else { emit(OCRResponse(status: "error", error: "不支持的命令行参数：\(arguments.joined(separator: " "))；\(usageMessage)"), to: output); return 2 }
            return serve(input: input, output: output)
        }
        guard arguments.isEmpty else { emit(OCRResponse(status: "error", error: "不支持的命令行参数：\(arguments.joined(separator: " "))；\(usageMessage)"), to: output); return 2 }
        let data = input.readDataToEndOfFile()
        guard !data.isEmpty else { emit(OCRResponse(status: "error", error: "stdin 没有收到请求 JSON；\(usageMessage)"), to: output); return 2 }
        guard let req = try? sharedDecoder.decode(OCRRequest.self, from: data) else { emit(OCRResponse(status: "error", error: "stdin 请求不是合法的 OCRRequest JSON"), to: output); return 2 }
        return autoreleasepool { let (resp, code) = dispatch(req); emit(resp, to: output); return code }
    }

    /// 常驻 NDJSON 模式：握手后逐行响应，单行错误不退出，EOF 立即退出 0。
    public static func serve(input: FileHandle, output: FileHandle) -> Int32 {
        emit(OCRResponse(status: "ready", proto: OCRProtocol.protoVersion, pid: ProcessInfo.processInfo.processIdentifier), to: output)
        var buf = Data(); var start = 0; let nl = UInt8(ascii: "\n")
        let tooLong = { emit(.failure(code: OCRProtocol.codeIO, message: "请求行超过 4 MiB 上限，已拒绝处理"), to: output) }
        while true {
            let chunk = input.availableData
            if chunk.isEmpty { return 0 }
            buf.append(chunk)
            while let idx = buf[start...].firstIndex(of: nl) {
                let line = buf[start..<idx]; start = idx + 1
                if line.isEmpty || line.allSatisfy({ $0 == 0x20 || $0 == 0x09 || $0 == 0x0D }) { continue }
                if line.count > maxServeLineBytes { tooLong(); continue }
                autoreleasepool { handleServeLine(line, output: output) }
            }
            if buf.count - start > maxServeLineBytes { tooLong(); buf.removeAll(keepingCapacity: false); start = 0 }
            else if start > 0 { buf.removeSubrange(buf.startIndex..<(buf.startIndex + start)); start = 0 }
        }
    }

    private static func handleServeLine(_ line: Data, output: FileHandle) {
        let req: OCRRequest
        do { req = try sharedDecoder.decode(OCRRequest.self, from: line) }
        catch { emit(.failure(code: OCRProtocol.codeDecodeFailed, message: "请求不是合法的 OCRRequest JSON：\(error)"), to: output); return }
        if req.op == OCRProtocol.opPing { emit(OCRResponse(status: "ready", text: "pong", id: req.id), to: output); return }
        emit(dispatch(req).response.withID(req.id), to: output)
    }

    public static func dispatch(_ request: OCRRequest) -> (response: OCRResponse, exitCode: Int32) {
        let path = request.path.trimmingCharacters(in: .whitespacesAndNewlines)
        let wrap = { (r: OCRResponse) -> (OCRResponse, Int32) in (r, r.status == "error" ? 1 : 0) }
        switch request.op {
        case "media_facts": return wrap(MediaFacts.read(URL(fileURLWithPath: path), image: request.mode == "image"))
        case OCRProtocol.opPing: return (OCRResponse(status: "ready", text: "pong", id: request.id), 0)
        case OCRProtocol.opOCR:
            guard !path.isEmpty else { return (.failure(code: OCRProtocol.codeIO, message: "ocr 请求缺少图片路径"), 1) }
            return wrap(VisionOCRRecognizer.recognize(imageURL: URL(fileURLWithPath: path)))
        case OCRProtocol.opThumb:
            let out = (request.out ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            guard !path.isEmpty, !out.isEmpty else { return (.failure(code: OCRProtocol.codeIO, message: "thumb 请求缺少原文件或输出路径"), 1) }
            return wrap(ThumbnailGenerator.generateJPEG(sourceURL: URL(fileURLWithPath: path), outURL: URL(fileURLWithPath: out)))
        case OCRProtocol.opEmbed:
            let mode = (request.mode ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            switch mode {
            case OCRProtocol.embedModeText:
                let text = request.text ?? ""
                guard !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return (.failure(code: OCRProtocol.codeIO, message: "embed(mode=text) 请求缺少文本"), 1) }
                return wrap(Embedder.embedText(text))
            case OCRProtocol.embedModeImage:
                guard !path.isEmpty else { return (.failure(code: OCRProtocol.codeIO, message: "embed(mode=image) 请求缺少图片路径"), 1) }
                return wrap(Embedder.embedImage(imageURL: URL(fileURLWithPath: path)))
            default: return (.failure(code: OCRProtocol.codeUnsupported, message: "embed 缺少有效 mode：\(mode)"), 1)
            }
        default: return (.failure(code: OCRProtocol.codeUnsupported, message: "不支持的操作：\(request.op)"), 1)
        }
    }

    private static let sharedEncoder: JSONEncoder = { let e = JSONEncoder(); e.outputFormatting = [.withoutEscapingSlashes]; return e }()
    private static let sharedDecoder = JSONDecoder()
    private static let newline = Data([0x0A])
    private static let encodeFailure = Data(#"{"status":"error","error":"OCRResponse 编码失败"}"#.utf8)

    public static func emit(_ response: OCRResponse, to output: FileHandle = .standardOutput) {
        output.write((try? sharedEncoder.encode(response)) ?? encodeFailure)
        output.write(newline)
    }
}
