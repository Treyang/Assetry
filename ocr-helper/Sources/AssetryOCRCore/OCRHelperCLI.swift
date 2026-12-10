import Foundation

public enum OCRHelperCLI {
    public static let checkText = "assetry-ocr-helper vision ok"
    public static let usageMessage =
        "用法：assetry-ocr-helper [--check | --serve | 从 stdin 读取一个 OCRRequest JSON，例如 {\"op\":\"ocr\",\"path\":\"/绝对路径/a.png\"}]"
    /// --serve 单行请求上限（4 MiB）。
    public static let maxServeLineBytes = 4 * 1024 * 1024

    @discardableResult
    public static func run(arguments: [String], input: FileHandle = .standardInput, output: FileHandle = .standardOutput) -> Int32 {
        if arguments.contains("--check") {
            emit(.ready(text: checkText), to: output)
            return 0
        }
        if arguments.contains("--serve") {
            guard arguments == ["--serve"] else {
                emit(OCRResponse(status: "error", error: "不支持的命令行参数：\(arguments.joined(separator: " "))；\(usageMessage)"), to: output)
                return 2
            }
            return serve(input: input, output: output)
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

    /// 常驻 NDJSON 模式：先写握手行（proto=2），再逐行读请求、串行处理并回带同 id 的响应行。
    /// 单行解码/处理失败只回 error 行绝不退出；stdin EOF 立即以 0 退出防孤儿进程。绝不向 stdout 写日志。
    public static func serve(input: FileHandle, output: FileHandle) -> Int32 {
        let handshake = OCRResponse(
            status: "ready",
            proto: OCRProtocol.protoVersion,
            pid: ProcessInfo.processInfo.processIdentifier
        )
        emit(handshake, to: output)

        var buffer = Data()
        let newline = UInt8(ascii: "\n")
        while true {
            let chunk = input.availableData
            if chunk.isEmpty {
                return 0 // EOF：立即退出，防孤儿进程。
            }
            buffer.append(chunk)
            while let newlineIndex = buffer.firstIndex(of: newline) {
                let line = Data(buffer[buffer.startIndex..<newlineIndex])
                buffer.removeSubrange(buffer.startIndex...newlineIndex)
                if line.isEmpty || line.allSatisfy({ $0 == 0x20 || $0 == 0x09 || $0 == 0x0D }) {
                    continue // 忽略纯空行（含 \r 空行）。
                }
                if line.count > maxServeLineBytes {
                    emit(.failure(code: OCRProtocol.codeIO, message: "请求行超过 4 MiB 上限，已拒绝处理"), to: output)
                    continue
                }
                handleServeLine(line, output: output)
            }
            if buffer.count > maxServeLineBytes {
                // 无换行的超长单行：回 error 并丢弃已缓冲内容，继续等下一行。
                emit(.failure(code: OCRProtocol.codeIO, message: "请求行超过 4 MiB 上限，已拒绝处理"), to: output)
                buffer.removeAll(keepingCapacity: false)
            }
        }
    }

    private static func handleServeLine(_ line: Data, output: FileHandle) {
        let request: OCRRequest
        do {
            request = try JSONDecoder().decode(OCRRequest.self, from: line)
        } catch {
            emit(.failure(code: OCRProtocol.codeDecodeFailed, message: "请求不是合法的 OCRRequest JSON：\(error)"), to: output)
            return
        }
        if request.op == OCRProtocol.opPing {
            emit(OCRResponse(status: "ready", text: "pong", id: request.id), to: output)
            return
        }
        let (response, _) = dispatch(request)
        emit(response.withID(request.id), to: output)
    }

    public static func dispatch(_ request: OCRRequest) -> (response: OCRResponse, exitCode: Int32) {
        let path = request.path.trimmingCharacters(in: .whitespacesAndNewlines)
        switch request.op {
        case OCRProtocol.opPing:
            return (OCRResponse(status: "ready", text: "pong", id: request.id), 0)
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
        case OCRProtocol.opEmbed:
            let mode = (request.mode ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            switch mode {
            case OCRProtocol.embedModeText:
                let text = request.text ?? ""
                guard !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
                    return (.failure(code: OCRProtocol.codeIO, message: "embed(mode=text) 请求缺少文本（text）"), 1)
                }
                let resp = Embedder.embedText(text)
                return (resp, resp.status == "error" ? 1 : 0)
            case OCRProtocol.embedModeImage:
                guard !path.isEmpty else { return (.failure(code: OCRProtocol.codeIO, message: "embed(mode=image) 请求缺少图片路径"), 1) }
                let resp = Embedder.embedImage(imageURL: URL(fileURLWithPath: path))
                return (resp, resp.status == "error" ? 1 : 0)
            default:
                return (.failure(code: OCRProtocol.codeUnsupported, message: "embed 请求缺少有效 mode（只支持 text / image），实际：\(mode.isEmpty ? "（空）" : mode)"), 1)
            }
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
