import AppKit
import AssetryOCRCore
import Foundation
import Testing

// MARK: - 测试夹具：真实渲染图片

/// 生成一张真实 PNG（可带文字，`text` 为 nil 时是纯白空白图）。
private func writeRenderedPNG(text: String?, named name: String) throws -> URL {
    let tempDir = FileManager.default.temporaryDirectory
        .appendingPathComponent("assetry-ocr-test-\(UUID().uuidString)", isDirectory: true)
    try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)

    let pngURL = tempDir.appendingPathComponent(name)
    let size = NSSize(width: 640, height: 180)
    let rep = try #require(
        NSBitmapImageRep(
            bitmapDataPlanes: nil,
            pixelsWide: Int(size.width),
            pixelsHigh: Int(size.height),
            bitsPerSample: 8,
            samplesPerPixel: 4,
            hasAlpha: true,
            isPlanar: false,
            colorSpaceName: .calibratedRGB,
            bytesPerRow: 0,
            bitsPerPixel: 0
        )
    )

    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
    NSColor.white.setFill()
    NSRect(origin: .zero, size: size).fill()

    if let text {
        let attrs: [NSAttributedString.Key: Any] = [
            .font: NSFont.boldSystemFont(ofSize: 48),
            .foregroundColor: NSColor.black
        ]
        NSAttributedString(string: text, attributes: attrs).draw(at: NSPoint(x: 80, y: 60))
    }
    NSGraphicsContext.restoreGraphicsState()

    let pngData = try #require(rep.representation(using: .png, properties: [:]))
    try pngData.write(to: pngURL)
    return pngURL
}

private func withTempImage<T>(text: String?, named name: String, _ body: (URL) throws -> T) throws -> T {
    let url = try writeRenderedPNG(text: text, named: name)
    defer { try? FileManager.default.removeItem(at: url.deletingLastPathComponent()) }
    return try body(url)
}

/// 定位已构建的 helper 二进制（与 swift test 同目录的 debug 产物）。
private func helperBinaryURL() throws -> URL {
    // 测试 bundle 位于 .build/<triple>/debug/；可执行文件同在该目录。
    let bundleDir = Bundle(for: BundleAnchor.self).bundleURL.deletingLastPathComponent()
    let candidate = bundleDir.appendingPathComponent("assetry-ocr-helper")
    if FileManager.default.isExecutableFile(atPath: candidate.path) {
        return candidate
    }
    throw TestFailure("找不到 helper 二进制：\(candidate.path)，请先 swift build")
}

private struct TestFailure: Error, CustomStringConvertible {
    let description: String
    init(_ description: String) { self.description = description }
}

/// 仅用于 Bundle(for:) 定位测试 bundle。
private final class BundleAnchor {}

/// 跑一次真实 helper 子进程，stdin 写入请求 JSON 后关闭，收集 stdout 与退出码。
/// 全程带超时，子进程挂起时杀掉并报错，绝不让测试永久等待。
private func runCLI(arguments: [String], stdinJSON: String?) throws -> (exitCode: Int32, stdout: String) {
    let binary = try helperBinaryURL()
    let process = Process()
    process.executableURL = binary
    process.arguments = arguments

    let inputPipe = Pipe()
    let outputPipe = Pipe()
    process.standardInput = inputPipe
    process.standardOutput = outputPipe
    process.standardError = FileHandle.nullDevice

    try process.run()

    // 写入后立即关写端，子进程的 readDataToEndOfFile 才能拿到 EOF。
    if let stdinJSON {
        inputPipe.fileHandleForWriting.write(Data(stdinJSON.utf8))
    }
    try? inputPipe.fileHandleForWriting.close()

    // 后台读 stdout，避免缓冲区写满阻塞子进程。
    let outputBox = OutputBox()
    let readerDone = DispatchSemaphore(value: 0)
    DispatchQueue.global().async {
        outputBox.data = outputPipe.fileHandleForReading.readDataToEndOfFile()
        readerDone.signal()
    }

    // 超时兜底：5 秒内不结束就杀子进程。
    let deadline = Date().addingTimeInterval(5)
    while process.isRunning && Date() < deadline {
        Thread.sleep(forTimeInterval: 0.02)
    }
    if process.isRunning {
        process.terminate()
        readerDone.wait()
        throw TestFailure("helper 子进程超过 5 秒未退出，已终止（疑似挂起）")
    }
    process.waitUntilExit()
    readerDone.wait()

    let stdout = String(decoding: outputBox.data ?? Data(), as: UTF8.self)
    return (process.terminationStatus, stdout)
}

private final class OutputBox: @unchecked Sendable {
    var data: Data?
}

private func decodeSingleJSONLine(_ stdout: String) throws -> [String: Any] {
    let trimmed = stdout.trimmingCharacters(in: .whitespacesAndNewlines)
    #expect(!trimmed.contains("\n"), "stdout 必须只有一行 JSON，实际为：\(stdout)")
    let data = try #require(trimmed.data(using: .utf8))
    return try #require(try JSONSerialization.jsonObject(with: data) as? [String: Any])
}

// MARK: - 识别行为

@Test("Apple Vision OCR Helper 能识别本地 PNG 图片里的文字")
func recognizesRealRenderedTextImage() throws {
    try withTempImage(text: "ASSETRY 2026", named: "sample.png") { pngURL in
        let result = VisionOCRRecognizer.recognize(imageURL: pngURL)
        #expect(result.status == "ready")
        #expect(result.code == nil)
        let recognized = (result.text ?? "").uppercased()
        #expect(recognized.contains("ASSETRY") || recognized.contains("2026"))
    }
}

@Test("空白图片返回 no_text 且不带正文")
func blankImageReturnsNoText() throws {
    try withTempImage(text: nil, named: "blank.png") { pngURL in
        let result = VisionOCRRecognizer.recognize(imageURL: pngURL)
        #expect(result.status == "no_text")
        #expect(result.text == nil)
        #expect(result.error == nil)
        #expect(result.code == nil)
    }
}

@Test("缺失图片路径返回清晰 error 且错误码为 io")
func missingImageReturnsError() {
    let missing = URL(fileURLWithPath: "/tmp/assetry-definitely-missing-\(UUID().uuidString).png")
    let result = VisionOCRRecognizer.recognize(imageURL: missing)
    #expect(result.status == "error")
    #expect(result.error != nil)
    #expect(result.code == "io")
}

@Test("0 字节图片解不出来时返回 decode_failed")
func zeroByteImageReturnsDecodeFailed() throws {
    let tempDir = FileManager.default.temporaryDirectory
        .appendingPathComponent("assetry-ocr-test-\(UUID().uuidString)", isDirectory: true)
    try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: tempDir) }

    let emptyURL = tempDir.appendingPathComponent("empty.png")
    try Data().write(to: emptyURL)

    let result = VisionOCRRecognizer.recognize(imageURL: emptyURL)
    #expect(result.status == "error")
    #expect(result.code == "decode_failed")
}

@Test("目录路径按 io 处理而不是 decode_failed")
func directoryPathReturnsIOError() throws {
    let tempDir = FileManager.default.temporaryDirectory
        .appendingPathComponent("assetry-ocr-test-\(UUID().uuidString)", isDirectory: true)
    try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: tempDir) }

    let result = VisionOCRRecognizer.recognize(imageURL: tempDir)
    #expect(result.status == "error")
    #expect(result.code == "io")
}

// MARK: - 分发表：op 与错误码

@Test("未知 op 返回 unsupported，退出码 1")
func unknownOperationReturnsUnsupported() {
    let (response, exitCode) = OCRHelperCLI.dispatch(OCRRequest(op: "pdftext", path: "/tmp/a.pdf"))
    #expect(response.status == "error")
    #expect(response.code == "unsupported")
    #expect(response.error != nil)
    #expect(exitCode == 1)
}

@Test("thumb 操作缺 out 返回 io，退出码 1")
func thumbWithoutOutReturnsIOError() {
    let (response, exitCode) = OCRHelperCLI.dispatch(
        OCRRequest(op: "thumb", path: "/tmp/a.png")
    )
    #expect(response.status == "error")
    #expect(response.code == "io")
    #expect(response.error != nil)
    #expect(exitCode == 1)
}

@Test("thumb 操作空路径返回 io，退出码 1")
func thumbEmptyPathReturnsIOError() throws {
    let dir = try makeTempDirectory()
    defer { try? FileManager.default.removeItem(at: dir) }

    let out = dir.appendingPathComponent("out.jpg.tmp")
    let (response, exitCode) = OCRHelperCLI.dispatch(
        OCRRequest(op: "thumb", path: "   ", out: out.path)
    )
    #expect(response.status == "error")
    #expect(response.code == "io")
    #expect(exitCode == 1)
    #expect(!FileManager.default.fileExists(atPath: out.path))
}

@Test("ocr 操作空路径返回 io，退出码 1")
func ocrEmptyPathReturnsIOError() {
    let (response, exitCode) = OCRHelperCLI.dispatch(OCRRequest(op: "ocr", path: "   "))
    #expect(response.status == "error")
    #expect(response.code == "io")
    #expect(exitCode == 1)
}

@Test("ocr 操作缺文件走 io 且退出码 1")
func ocrMissingFileExitsOne() {
    let missing = "/tmp/assetry-definitely-missing-\(UUID().uuidString).png"
    let (response, exitCode) = OCRHelperCLI.dispatch(OCRRequest(op: "ocr", path: missing))
    #expect(response.status == "error")
    #expect(response.code == "io")
    #expect(exitCode == 1)
}

@Test("ocr 操作有字返回 ready 且退出码 0")
func ocrReadyExitsZero() throws {
    try withTempImage(text: "ASSETRY 2026", named: "dispatch.png") { pngURL in
        let (response, exitCode) = OCRHelperCLI.dispatch(OCRRequest(op: "ocr", path: pngURL.path))
        #expect(response.status == "ready")
        #expect(exitCode == 0)
    }
}

// MARK: - embed：文本与图片向量（018 M5）

private func l2Norm(_ vector: [Float]) -> Double {
    vector.reduce(0) { $0 + Double($1) * Double($1) }.squareRoot()
}

private func cosineSimilarity(_ a: [Float], _ b: [Float]) -> Double {
    let dot = zip(a, b).map { Double($0) * Double($1) }.reduce(0, +)
    let denom = l2Norm(a) * l2Norm(b)
    return denom == 0 ? 0 : dot / denom
}

@Test("embed(mode=text) 英文与中文共享统一简体中文向量空间与 model_key")
func embedTextEnglishVector() throws {
    let enResp = Embedder.embedText("a cute cat playing in the garden")
    let zhResp = Embedder.embedText("花园里的猫")
    #expect(enResp.status == "ready")
    #expect(enResp.dim == 512)
    #expect(enResp.modelKey == zhResp.modelKey)
    let vec = try #require(enResp.vector)
    #expect(abs(l2Norm(vec) - 1.0) < 0.001)
}

@Test("embed(mode=text) 空文本返回结构化 error 且退出码 1")
func embedTextEmptyReturnsError() {
    let (response, exitCode) = OCRHelperCLI.dispatch(
        OCRRequest(op: "embed", mode: "text", text: "   ")
    )
    #expect(response.status == "error")
    #expect(response.error != nil)
    #expect(exitCode == 1)
}

@Test("embed 缺少或非法 mode 返回 error 且退出码 1")
func embedMissingModeReturnsError() {
    let (response, exitCode) = OCRHelperCLI.dispatch(
        OCRRequest(op: "embed", path: "", text: "你好")
    )
    #expect(response.status == "error")
    #expect(exitCode == 1)
}

@Test("embed 成功响应的 JSON key 含 vector/dim/model_key，非 embed 响应不含这三键")
func embedResponseJSONKeys() throws {
    let encoder = JSONEncoder()
    encoder.outputFormatting = [.withoutEscapingSlashes]

    let embedData = try encoder.encode(Embedder.embedText("花园里的猫"))
    let embedJSON = try #require(try JSONSerialization.jsonObject(with: embedData) as? [String: Any])
    #expect(embedJSON["status"] as? String == "ready")
    #expect((embedJSON["vector"] as? [Any])?.count == 512)
    #expect(embedJSON["dim"] as? Int == 512)
    #expect(embedJSON["model_key"] as? String == "swift:nl-contextual-zh-v1")

    let plainData = try encoder.encode(OCRResponse.ready(text: "hello"))
    let plain = try #require(try JSONSerialization.jsonObject(with: plainData) as? [String: Any])
    #expect(plain["vector"] == nil && plain["dim"] == nil && plain["model_key"] == nil)
}

@Test("OCRRequest 能解码 Go 侧 embed JSON（mode/text 可选字段）")
func embedRequestDecodesGoJSONKeys() throws {
    let textJSON = Data(#"{"op":"embed","mode":"text","path":"","text":"你好"}"#.utf8)
    let textReq = try JSONDecoder().decode(OCRRequest.self, from: textJSON)
    #expect(textReq.op == "embed")
    #expect(textReq.mode == "text")
    #expect(textReq.text == "你好")
    #expect(textReq.path == "")

    let imageJSON = Data(#"{"op":"embed","mode":"image","path":"/tmp/a.png","id":7}"#.utf8)
    let imageReq = try JSONDecoder().decode(OCRRequest.self, from: imageJSON)
    #expect(imageReq.mode == "image")
    #expect(imageReq.path == "/tmp/a.png")
    #expect(imageReq.id == 7)
}

// MARK: - 缩略图：真实 Quick Look 生成

/// 建一个带随机后缀的临时目录；调用方负责清理。
private func makeTempDirectory() throws -> URL {
    let dir = FileManager.default.temporaryDirectory
        .appendingPathComponent("assetry-thumb-test-\(UUID().uuidString)", isDirectory: true)
    try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    return dir
}

/// 断言文件是真实 JPEG：FF D8 开头、非空、能被 AppKit 解码出像素。
private func expectRealJPEG(at url: URL) throws {
    let data = try Data(contentsOf: url)
    #expect(!data.isEmpty, "缩略图输出不能是空文件")
    #expect(data.prefix(2) == Data([0xFF, 0xD8]), "缩略图必须是 JPEG（FF D8 开头）")
    let bitmap = try #require(NSBitmapImageRep(data: data), "缩略图必须能被解码")
    #expect(bitmap.pixelsWide > 0 && bitmap.pixelsHigh > 0)
}

@Test("thumb 对不存在的源文件返回 io，退出码 1，且不写输出")
func thumbMissingSourceReturnsIO() throws {
    let dir = try makeTempDirectory()
    defer { try? FileManager.default.removeItem(at: dir) }

    let missing = dir.appendingPathComponent("missing-\(UUID().uuidString).png")
    let out = dir.appendingPathComponent("missing.jpg.tmp")
    let (response, exitCode) = OCRHelperCLI.dispatch(
        OCRRequest(op: "thumb", path: missing.path, out: out.path)
    )
    #expect(response.status == "error")
    #expect(response.code == "io")
    #expect(response.error != nil)
    #expect(exitCode == 1)
    #expect(!FileManager.default.fileExists(atPath: out.path))
}

@Test("thumb 对伪装成 PNG 的纯文本返回 decode_failed，不拿图标冒充成功")
func thumbTextMasqueradingAsImageReturnsDecodeFailed() throws {
    let dir = try makeTempDirectory()
    defer { try? FileManager.default.removeItem(at: dir) }

    let fake = dir.appendingPathComponent("fake.png")
    try Data("这不是图片，只是纯文本伪装成图片。".utf8).write(to: fake)
    let out = dir.appendingPathComponent("fake.jpg.tmp")
    let (response, exitCode) = OCRHelperCLI.dispatch(
        OCRRequest(op: "thumb", path: fake.path, out: out.path)
    )
    #expect(response.status == "error")
    #expect(response.code == "decode_failed")
    #expect(response.error != nil)
    #expect(exitCode == 1)
    #expect(!FileManager.default.fileExists(atPath: out.path), "失败时不得留下任何输出文件")
}

@Test("thumb 对 0 字节图片返回 decode_failed")
func thumbEmptyImageReturnsDecodeFailed() throws {
    let dir = try makeTempDirectory()
    defer { try? FileManager.default.removeItem(at: dir) }

    let empty = dir.appendingPathComponent("empty.png")
    try Data().write(to: empty)
    let out = dir.appendingPathComponent("empty.jpg.tmp")
    let (response, exitCode) = OCRHelperCLI.dispatch(
        OCRRequest(op: "thumb", path: empty.path, out: out.path)
    )
    #expect(response.status == "error")
    #expect(response.code == "decode_failed")
    #expect(exitCode == 1)
    #expect(!FileManager.default.fileExists(atPath: out.path))
}

@Test("thumb 输出目录不存在时返回 io，不静默创建目录")
func thumbMissingOutputDirectoryReturnsIO() throws {
    try withTempImage(text: nil, named: "thumb-no-dir.png") { pngURL in
        let out = pngURL.deletingLastPathComponent()
            .appendingPathComponent("no-such-dir", isDirectory: true)
            .appendingPathComponent("out.jpg.tmp")
        let (response, exitCode) = OCRHelperCLI.dispatch(
            OCRRequest(op: "thumb", path: pngURL.path, out: out.path)
        )
        #expect(response.status == "error")
        #expect(response.code == "io")
        #expect(exitCode == 1)
        #expect(!FileManager.default.fileExists(atPath: out.path))
    }
}

@Test("thumb 对没有内容缩略图的格式回退系统图标，且写出真实 JPEG")
func thumbFallsBackToSystemIcon() throws {
    let dir = try makeTempDirectory()
    defer { try? FileManager.default.removeItem(at: dir) }

    // 压缩包没有内容预览，Quick Look 只给类型图标；图标同样是真实可解码图片，不属于伪造成功。
    let archive = dir.appendingPathComponent("sample.zip")
    try Data(repeating: 0x41, count: 4096).write(to: archive)
    let out = dir.appendingPathComponent("sample.jpg.tmp")
    let (response, exitCode) = OCRHelperCLI.dispatch(
        OCRRequest(op: "thumb", path: archive.path, out: out.path)
    )
    #expect(response.status == "ready")
    #expect(exitCode == 0)
    try expectRealJPEG(at: out)
}

// MARK: - 重型系统服务测试（串行套件）

/// Quick Look 缩略图、Vision 特征打印与 NL 上下文嵌入是三条共享系统守护进程的重活；
/// 自由并行测时它们彼此挤占守护进程队列，出现过缩略图请求排队超时的假失败。
/// 故把这四条真正调用重型渲染/推理的用例收进与 HelperCLITests 同口径的串行套件（断言逐字不变）。
@Suite(.serialized)
struct SerializedMediaTests {

    @Test("thumb 为真实 PNG 生成非空 JPEG，退出码 0")
    func thumbGeneratesJPEGForRealImage() throws {
        try withTempImage(text: "ASSETRY 2026", named: "thumb-src.png") { pngURL in
            let out = pngURL.deletingLastPathComponent().appendingPathComponent("real.jpg.tmp")
            let (response, exitCode) = OCRHelperCLI.dispatch(
                OCRRequest(op: "thumb", path: pngURL.path, out: out.path)
            )
            #expect(response.status == "ready")
            #expect(response.text == "")
            #expect(response.code == nil)
            #expect(response.error == nil)
            #expect(exitCode == 0)
            #expect(FileManager.default.fileExists(atPath: out.path))
            try expectRealJPEG(at: out)
        }
    }

    @Test("embed(mode=text) 中文文本得到 512 维归一化向量且语义近邻更相似")
    func embedTextChineseVectorSemantics() throws {
        let cat = Embedder.embedText("这是一只可爱的猫在花园里玩耍")
        #expect(cat.status == "ready")
        #expect(cat.modelKey == "swift:nl-contextual-zh-v1")
        #expect(cat.dim == 512)
        let catVec = try #require(cat.vector)
        #expect(catVec.count == 512)
        #expect(abs(l2Norm(catVec) - 1.0) < 0.001, "文本向量应 L2 归一化，实际模长 \(l2Norm(catVec))")

        let similar = try #require(Embedder.embedText("花园里的猫咪在快乐地玩").vector)
        let dissimilar = try #require(Embedder.embedText("股票市场今天大幅下跌").vector)
        let simScore = cosineSimilarity(catVec, similar)
        let disScore = cosineSimilarity(catVec, dissimilar)
        #expect(simScore > disScore, "语义相近文本余弦（\(simScore)）应高于无关文本（\(disScore)）")
    }

    @Test("embed(mode=image) 动态 PNG 得到 768 维归一化特征向量，同图两次结果一致")
    func embedImageDynamicPNG() throws {
        try withTempImage(text: "CAT 2026", named: "embed-src.png") { pngURL in
            let (response, exitCode) = OCRHelperCLI.dispatch(
                OCRRequest(op: "embed", path: pngURL.path, mode: "image")
            )
            #expect(response.status == "ready")
            #expect(exitCode == 0)
            #expect(response.modelKey == "swift:vn-featureprint-v1")
            #expect(response.dim == 768)
            let vec = try #require(response.vector)
            #expect(vec.count == 768)
            #expect(abs(l2Norm(vec) - 1.0) < 0.001, "图片特征应 L2 归一化，实际模长 \(l2Norm(vec))")

            let again = try #require(Embedder.embedImage(imageURL: pngURL).vector)
            #expect(abs(cosineSimilarity(vec, again) - 1.0) < 0.001, "同一图片两次特征余弦应为 1")
        }
    }

    @Test("embed(mode=image) 伪装成图片的纯文本返回 decode_failed")
    func embedImageBadFileDecodeFailed() throws {
        let dir = try makeTempDirectory()
        defer { try? FileManager.default.removeItem(at: dir) }

        let fake = dir.appendingPathComponent("fake.png")
        try Data("这不是图片，只是纯文本伪装成图片。".utf8).write(to: fake)
        let (response, exitCode) = OCRHelperCLI.dispatch(
            OCRRequest(op: "embed", path: fake.path, mode: "image")
        )
        #expect(response.status == "error")
        #expect(response.code == "decode_failed")
        #expect(exitCode == 1)
    }
}

// MARK: - JSON 契约：与 Go 侧字段一一对应

@Test("OCRRequest 能精确解码 Go 侧发出的 JSON key")
func ocrRequestDecodesGoJSONKeys() throws {
    let ocrJSON = Data(#"{"op":"ocr","path":"/tmp/a.png"}"#.utf8)
    let ocr = try JSONDecoder().decode(OCRRequest.self, from: ocrJSON)
    #expect(ocr.op == OCRProtocol.opOCR)
    #expect(ocr.path == "/tmp/a.png")
    #expect(ocr.out == nil)

    let thumbJSON = Data(#"{"op":"thumb","path":"/tmp/a.png","out":"/tmp/a.jpg"}"#.utf8)
    let thumb = try JSONDecoder().decode(OCRRequest.self, from: thumbJSON)
    #expect(thumb.op == OCRProtocol.opThumb)
    #expect(thumb.out == "/tmp/a.jpg")
}

@Test("OCRResponse 的 JSON key 与 Go 侧 OCRHelperResult 完全一致")
func ocrResponseEncodesProtocolKeys() throws {
    let encoder = JSONEncoder()
    encoder.outputFormatting = [.withoutEscapingSlashes]

    let readyData = try encoder.encode(OCRResponse.ready(text: "资产 / 2026"))
    let ready = try #require(try JSONSerialization.jsonObject(with: readyData) as? [String: Any])
    #expect(Set(ready.keys) == ["status", "text"])
    #expect(ready["status"] as? String == "ready")
    #expect(ready["text"] as? String == "资产 / 2026")

    let noTextData = try encoder.encode(OCRResponse.noText())
    let noText = try #require(try JSONSerialization.jsonObject(with: noTextData) as? [String: Any])
    #expect(Set(noText.keys) == ["status"])
    #expect(noText["status"] as? String == "no_text")

    let errorData = try encoder.encode(
        OCRResponse.failure(code: OCRProtocol.codeDecodeFailed, message: "无法解码图片")
    )
    let error = try #require(try JSONSerialization.jsonObject(with: errorData) as? [String: Any])
    #expect(Set(error.keys) == ["status", "error", "code"])
    #expect(error["status"] as? String == "error")
    #expect(error["code"] as? String == "decode_failed")
}

@Test("Go 侧错误响应样例能被 OCRResponse 解出 code")
func ocrResponseDecodesGoErrorSample() throws {
    let raw = Data(#"{"status":"error","code":"decode_failed","error":"无法解码图片"}"#.utf8)
    let response = try JSONDecoder().decode(OCRResponse.self, from: raw)
    #expect(response.status == "error")
    #expect(response.code == "decode_failed")
    #expect(response.error == "无法解码图片")
    #expect(response.text == nil)
}

// MARK: - CLI 层：真实 stdin / stdout

/// 这些用例都会 fork 真实 helper 子进程并读写管道。
/// Foundation 的 Process/Pipe 在并行 fork 下会死锁（已实测并行全量挂起、串行全过），
/// 因此整个套件标记 .serialized 串行执行；套件内每个用例另有 5 秒子进程超时兜底。
@Suite(.serialized)
struct HelperCLITests {

    @Test("--check 输出与 scripts/verify.sh 依赖的内容完全一致")
    func checkFlagKeepsLegacyOutput() throws {
        let (exitCode, stdout) = try runCLI(arguments: ["--check"], stdinJSON: nil)
        #expect(exitCode == 0)
        // verify.sh 依赖的是字段内容，JSON key 顺序由编码器决定，不逐字符比较。
        let json = try decodeSingleJSONLine(stdout)
        #expect(json["status"] as? String == "ready")
        #expect(json["text"] as? String == "assetry-ocr-helper vision ok")
    }

    @Test("无参数时从 stdin 读 OCRRequest 并输出单行 OCRResponse")
    func cliReadsRequestFromStdin() throws {
        try withTempImage(text: "ASSETRY 2026", named: "stdin.png") { pngURL in
            let request = #"{"op":"ocr","path":"\#(pngURL.path)","out":""}"#
            let (exitCode, stdout) = try runCLI(arguments: [], stdinJSON: request)
            #expect(exitCode == 0)
            let json = try decodeSingleJSONLine(stdout)
            #expect(json["status"] as? String == "ready")
            let text = (json["text"] as? String ?? "").uppercased()
            #expect(text.contains("ASSETRY") || text.contains("2026"))
        }
    }

    @Test("stdin 缺文件请求返回 io 且退出码 1")
    func cliMissingFileExitsOne() throws {
        let missing = "/tmp/assetry-definitely-missing-\(UUID().uuidString).png"
        let (exitCode, stdout) = try runCLI(
            arguments: [],
            stdinJSON: #"{"op":"ocr","path":"\#(missing)"}"#
        )
        #expect(exitCode == 1)
        let json = try decodeSingleJSONLine(stdout)
        #expect(json["status"] as? String == "error")
        #expect(json["code"] as? String == "io")
    }

    @Test("stdin 未知 op 返回 unsupported 且退出码 1")
    func cliUnknownOpReturnsUnsupported() throws {
        let (exitCode, stdout) = try runCLI(arguments: [], stdinJSON: #"{"op":"pdftext","path":"/tmp/a.pdf"}"#)
        #expect(exitCode == 1)
        let json = try decodeSingleJSONLine(stdout)
        #expect(json["code"] as? String == "unsupported")
    }

    @Test("stdin 空白图返回 no_text 且退出码 0")
    func cliBlankImageExitsZero() throws {
        try withTempImage(text: nil, named: "blank-stdin.png") { pngURL in
            let (exitCode, stdout) = try runCLI(arguments: [], stdinJSON: #"{"op":"ocr","path":"\#(pngURL.path)"}"#)
            #expect(exitCode == 0)
            let json = try decodeSingleJSONLine(stdout)
            #expect(json["status"] as? String == "no_text")
        }
    }

    @Test("stdin thumb 请求真实写出 JPEG 且退出码 0")
    func cliThumbWritesJPEG() throws {
        try withTempImage(text: "ASSETRY 2026", named: "thumb-cli.png") { pngURL in
            let out = pngURL.deletingLastPathComponent().appendingPathComponent("thumb-cli.jpg.tmp")
            let request = #"{"op":"thumb","path":"\#(pngURL.path)","out":"\#(out.path)"}"#
            let (exitCode, stdout) = try runCLI(arguments: [], stdinJSON: request)
            #expect(exitCode == 0)
            let json = try decodeSingleJSONLine(stdout)
            #expect(json["status"] as? String == "ready")
            try expectRealJPEG(at: out)
        }
    }

    @Test("stdin thumb 缺文件返回 io 且退出码 1")
    func cliThumbMissingFileExitsOne() throws {
        let dir = try makeTempDirectory()
        defer { try? FileManager.default.removeItem(at: dir) }

        let missing = dir.appendingPathComponent("missing.png")
        let out = dir.appendingPathComponent("missing.jpg.tmp")
        let request = #"{"op":"thumb","path":"\#(missing.path)","out":"\#(out.path)"}"#
        let (exitCode, stdout) = try runCLI(arguments: [], stdinJSON: request)
        #expect(exitCode == 1)
        let json = try decodeSingleJSONLine(stdout)
        #expect(json["status"] as? String == "error")
        #expect(json["code"] as? String == "io")
        #expect(!FileManager.default.fileExists(atPath: out.path))
    }

    @Test("stdin embed(mode=text) 返回 512 维向量且退出码 0")
    func cliEmbedTextReturnsVector() throws {
        let (exitCode, stdout) = try runCLI(
            arguments: [],
            stdinJSON: #"{"op":"embed","mode":"text","path":"","text":"花园里的猫"}"#
        )
        #expect(exitCode == 0)
        let json = try decodeSingleJSONLine(stdout)
        #expect(json["status"] as? String == "ready")
        #expect(json["dim"] as? Int == 512)
        #expect(json["model_key"] as? String == "swift:nl-contextual-zh-v1")
        #expect((json["vector"] as? [Any])?.count == 512)
    }

    @Test("stdin 不是合法 JSON 按用法错误处理，退出码 2")
    func cliRejectsMalformedJSON() throws {
        let (exitCode, stdout) = try runCLI(arguments: [], stdinJSON: "not-a-json")
        #expect(exitCode == 2)
        let json = try decodeSingleJSONLine(stdout)
        #expect(json["status"] as? String == "error")
    }

    @Test("stdin 没有任何内容时退出码 2 并给出用法提示")
    func cliRejectsEmptyStdin() throws {
        let (exitCode, stdout) = try runCLI(arguments: [], stdinJSON: nil)
        #expect(exitCode == 2)
        let json = try decodeSingleJSONLine(stdout)
        #expect((json["error"] as? String ?? "").contains("stdin"))
    }

    @Test("位置参数（旧协议）不再接受，退出码 2")
    func cliRejectsPositionalArguments() throws {
        let (exitCode, stdout) = try runCLI(arguments: ["/tmp/legacy-path.png"], stdinJSON: nil)
        #expect(exitCode == 2)
        let json = try decodeSingleJSONLine(stdout)
        #expect(json["status"] as? String == "error")
    }

    @Test("--serve 握手后同进程连续处理 ping/ocr/thumb 并在 EOF 时退出 0")
    func serveModeHandlesConsecutiveRequestsThenExitsOnEOF() throws {
        try withTempImage(text: "ASSETRY 2026", named: "serve.png") { pngURL in
            let out = pngURL.deletingLastPathComponent().appendingPathComponent("serve-out.jpg.tmp")
            let binary = try helperBinaryURL()
            let process = Process()
            process.executableURL = binary
            process.arguments = ["--serve"]
            let inputPipe = Pipe()
            let outputPipe = Pipe()
            process.standardInput = inputPipe
            process.standardOutput = outputPipe
            process.standardError = FileHandle.nullDevice
            try process.run()

            let box = ServeOutputBox()
            DispatchQueue.global().async {
                while true {
                    let chunk = outputPipe.fileHandleForReading.availableData
                    if chunk.isEmpty { break }
                    box.append(chunk)
                }
                box.markEOF()
            }

            func sendLine(_ line: String) {
                inputPipe.fileHandleForWriting.write(Data((line + "\n").utf8))
            }
            func waitForLines(_ count: Int) throws -> [String] {
                let deadline = Date().addingTimeInterval(10)
                while Date() < deadline {
                    let lines = box.lines()
                    if lines.count >= count { return lines }
                    if box.isEOF { break }
                    Thread.sleep(forTimeInterval: 0.02)
                }
                throw TestFailure("三次请求未在超时内收齐响应，当前已收行：\(box.lines())")
            }
            func decodeLine(_ line: String) throws -> [String: Any] {
                try #require(try JSONSerialization.jsonObject(with: Data(line.utf8)) as? [String: Any])
            }

            // 1) 握手行：proto=2、status=ready、pid 为进程号。
            let afterHandshake = try waitForLines(1)
            let handshake = try decodeLine(afterHandshake[0])
            #expect(handshake["proto"] as? Int == 2)
            #expect(handshake["status"] as? String == "ready")
            #expect(handshake["pid"] as? Int == Int(process.processIdentifier))
            #expect(process.isRunning, "握手后进程应保持常驻等待请求")

            // 2) 连续三条请求（中间不关闭 stdin），逐条校验同 id 响应与同进程。
            sendLine(#"{"id":1,"op":"ping","path":""}"#)
            let afterPing = try waitForLines(2)
            let ping = try decodeLine(afterPing[1])
            #expect(ping["id"] as? Int == 1)
            #expect(ping["status"] as? String == "ready")
            #expect(ping["text"] as? String == "pong")
            #expect(process.isRunning)

            sendLine(#"{"id":2,"op":"ocr","path":"\#(pngURL.path)"}"#)
            let afterOCR = try waitForLines(3)
            let ocr = try decodeLine(afterOCR[2])
            #expect(ocr["id"] as? Int == 2)
            #expect(ocr["status"] as? String == "ready")
            #expect(process.isRunning)

            // 018 M5：常驻模式下 embed(mode=text) 复用进程内已加载模型，两条同进程请求均返回向量。
            sendLine(#"{"id":3,"op":"embed","mode":"text","path":"","text":"花园里的猫在玩耍"}"#)
            let afterEmbed = try waitForLines(4)
            let embedResp = try decodeLine(afterEmbed[3])
            #expect(embedResp["id"] as? Int == 3)
            #expect(embedResp["status"] as? String == "ready")
            #expect(embedResp["dim"] as? Int == 512)
            #expect(embedResp["model_key"] as? String == "swift:nl-contextual-zh-v1")
            #expect((embedResp["vector"] as? [Any])?.count == 512)
            #expect(process.isRunning)

            sendLine(#"{"id":4,"op":"thumb","path":"\#(pngURL.path)","out":"\#(out.path)"}"#)
            let afterThumb = try waitForLines(5)
            let thumb = try decodeLine(afterThumb[4])
            #expect(thumb["id"] as? Int == 4)
            #expect(thumb["status"] as? String == "ready")
            try expectRealJPEG(at: out)
            #expect(process.isRunning, "多条请求后进程仍应常驻，证明是同一长连接进程")

            // 3) 关闭 stdin（EOF）后进程以 0 退出，不留孤儿。
            try? inputPipe.fileHandleForWriting.close()
            let deadline = Date().addingTimeInterval(5)
            while process.isRunning && Date() < deadline {
                Thread.sleep(forTimeInterval: 0.02)
            }
            if process.isRunning {
                process.terminate()
                throw TestFailure("--serve 关闭 stdin 后 5 秒未退出，疑似孤儿进程")
            }
            process.waitUntilExit()
            #expect(process.terminationStatus == 0)
        }
    }
}

/// --serve 交互测试的并发输出收集盒（后台读管道 chunk，主线程轮询已收行数）。
private final class ServeOutputBox: @unchecked Sendable {
    private var data = Data()
    private let lock = NSLock()
    private(set) var isEOF = false

    func append(_ chunk: Data) {
        lock.lock()
        data.append(chunk)
        lock.unlock()
    }

    func markEOF() {
        lock.lock()
        isEOF = true
        lock.unlock()
    }

    func lines() -> [String] {
        lock.lock()
        defer { lock.unlock() }
        let text = String(decoding: data, as: UTF8.self)
        return text.split(separator: "\n", omittingEmptySubsequences: true).map(String.init)
    }
}

@Test("检索属性从真实图片读取原始尺寸")
func recognizeMediaFacts() throws {
    try withTempImage(text: "ASSET", named: "facts.png") { url in
        let (response, code) = OCRHelperCLI.dispatch(OCRRequest(op: "media_facts", path: url.path, mode: "image"))
        #expect(code == 0)
        let data = Data(try #require(response.text).utf8)
        let fields = try #require(JSONSerialization.jsonObject(with: data) as? [String: Any])
        #expect(fields["width"] as? Int == 640)
        #expect(fields["height"] as? Int == 180)
        #expect(fields["labels"] is String)
    }
}

// MARK: - OCR 几何二次排版（段落合并与分段保留）

@Test("OCR 二次排版：段内中文/英文折行自动合并，大段距、标题与列表项保持独立")
func reflowOCRBlocksMergesParagraphsAndPreservesStructure() {
    let blocks: [OCRTextBlock] = [
        // 顶部标题（字号较大）
        OCRTextBlock(text: "产品定位说明", minX: 0.10, minY: 0.86, maxX: 0.42, maxY: 0.94),
        // 第一段：两行紧凑折行（中文无缝合并）
        OCRTextBlock(text: "本工具聚焦于本地多模态资产管理，通过顶部挂线", minX: 0.10, minY: 0.74, maxX: 0.88, maxY: 0.79),
        OCRTextBlock(text: "实现零摩擦收容并保留完整原件。", minX: 0.10, minY: 0.67, maxX: 0.62, maxY: 0.72),
        // 第二段：大段距后的英文折行（含连字符断词与空格拼接）
        OCRTextBlock(text: "Local multimodal assets stay under your con-", minX: 0.10, minY: 0.50, maxX: 0.87, maxY: 0.55),
        OCRTextBlock(text: "trol while external agents query cleanly.", minX: 0.10, minY: 0.43, maxX: 0.75, maxY: 0.48),
        // 列表项保持逐行独立
        OCRTextBlock(text: "1. 绝不手工画关系图", minX: 0.10, minY: 0.30, maxX: 0.48, maxY: 0.35),
        OCRTextBlock(text: "2. 绝不静默写入正式资产树", minX: 0.10, minY: 0.23, maxX: 0.55, maxY: 0.28),
    ]
    let result = VisionOCRRecognizer.reflowBlocks(blocks)
    let expected = [
        "产品定位说明",
        "本工具聚焦于本地多模态资产管理，通过顶部挂线实现零摩擦收容并保留完整原件。",
        "Local multimodal assets stay under your control while external agents query cleanly.",
        "1. 绝不手工画关系图\n2. 绝不静默写入正式资产树",
    ].joined(separator: "\n\n")
    #expect(result == expected)
}

@Test("OCR 二次排版：同一视觉行左右分块合并为一行，首行缩进后第二行归位不拆段")
func reflowOCRBlocksHandlesSameRowFragmentsAndIndentedParagraph() {
    let blocks: [OCRTextBlock] = [
        // 同行左右碎片
        OCRTextBlock(text: "2027", minX: 0.10, minY: 0.80, maxX: 0.22, maxY: 0.85),
        OCRTextBlock(text: "年度路线", minX: 0.24, minY: 0.80, maxX: 0.45, maxY: 0.85),
        // 首行缩进段落 + 归位第二行
        OCRTextBlock(text: "第一段首行缩进两个汉字宽度然后继续写满", minX: 0.18, minY: 0.62, maxX: 0.88, maxY: 0.67),
        OCRTextBlock(text: "第二行回到正常左边界继续同一段落。", minX: 0.10, minY: 0.55, maxX: 0.72, maxY: 0.60),
    ]
    let result = VisionOCRRecognizer.reflowBlocks(blocks)
    #expect(result == "2027年度路线\n\n第一段首行缩进两个汉字宽度然后继续写满第二行回到正常左边界继续同一段落。")
}
