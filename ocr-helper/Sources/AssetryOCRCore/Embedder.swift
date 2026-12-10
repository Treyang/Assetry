import Foundation
import NaturalLanguage
import Vision

/// 端侧语义嵌入（018 M5）：文本统一走 NLContextualEmbedding(.simplifiedChinese)（中英统一 512 维向量空间），
/// 仅当本机缺失简体中文模型资产时回退 .english 并以独立 model_key 标示，严禁不同向量空间共用 model_key；
/// 图片走 VNGenerateImageFeaturePrintRequest；均输出 L2 归一化向量。
/// 零第三方依赖，仅使用系统框架。常驻（--serve）进程内按语言缓存已加载模型实例，
/// load() 每种语言只执行一次，避免每次约 300ms 的冷载；单次模式每次进程都会冷载一次（可接受）。
public enum Embedder {
    public static let textModelKey = "swift:nl-contextual-zh-v1"
    public static let fallbackEnglishTextModelKey = "swift:nl-contextual-en-v1"
    public static let imageModelKey = "swift:vn-featureprint-v1"

    // 已加载模型缓存（按语言）；锁内读写保证并发取用与只加载一次。
    private static let cache = ModelCache()

    /// 文本嵌入：统一使用简体中文多语种模型（中英文处于同一向量空间，跨语种检索与相似素材可比）；
    /// 若本机未装中文模型资产，则回退英文模型并返回独立 modelKey（swift:nl-contextual-en-v1）。
    public static func embedText(_ text: String) -> OCRResponse {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            return .failure(code: OCRProtocol.codeIO, message: "embed 文本请求缺少文本（text 为空）")
        }
        // NLContextualEmbedding 底层 CoreML/Espresso 实例不支持多线程并发推理；
        // 持锁串行化模型加载、推理与子词枚举（单次 ~10ms），彻底杜绝多线程并发调用触发 SIGSEGV。
        cache.lock.lock()
        defer { cache.lock.unlock() }
        guard let (model, language, modelKey) = resolveTextModelLocked() else {
            return .failure(code: OCRProtocol.codeIO, message: "本地文本嵌入模型不可用：简体中文与英文模型资产均不在本机或加载失败（已跳过下载，检索将回落关键词）")
        }
        let result: NLContextualEmbeddingResult
        do {
            result = try model.embeddingResult(for: trimmed, language: language)
        } catch {
            return .failure(code: OCRProtocol.codeIO, message: "文本嵌入执行失败：\(error.localizedDescription)")
        }
        var sum: [Double] = []
        var tokenCount = 0
        result.enumerateTokenVectors(in: trimmed.startIndex..<trimmed.endIndex) { vector, _ in
            if sum.isEmpty {
                sum = Array(repeating: 0, count: vector.count)
            }
            for i in 0..<min(sum.count, vector.count) {
                sum[i] += vector[i]
            }
            tokenCount += 1
            return true
        }
        guard tokenCount > 0, !sum.isEmpty else {
            return .failure(code: OCRProtocol.codeIO, message: "文本嵌入未产生任何子词向量：输入可能全部被模型截断")
        }
        let mean = sum.map { Float($0 / Double(tokenCount)) }
        guard let normalized = l2Normalized(mean) else {
            return .failure(code: OCRProtocol.codeIO, message: "文本嵌入得到零向量，无法归一化")
        }
        return .embedReady(vector: normalized, modelKey: modelKey)
    }

    /// 图片特征嵌入：Vision Feature Print 提取后 L2 归一化。解码失败返回 decode_failed。
    public static func embedImage(imageURL: URL) -> OCRResponse {
        var isDir: ObjCBool = false
        guard FileManager.default.fileExists(atPath: imageURL.path, isDirectory: &isDir) else {
            return .failure(code: OCRProtocol.codeIO, message: "图片文件不存在：\(imageURL.path)")
        }
        guard !isDir.boolValue else {
            return .failure(code: OCRProtocol.codeIO, message: "图片路径是目录而不是文件：\(imageURL.path)")
        }
        guard FileManager.default.isReadableFile(atPath: imageURL.path) else {
            return .failure(code: OCRProtocol.codeIO, message: "图片文件不可读：\(imageURL.path)")
        }
        let request = VNGenerateImageFeaturePrintRequest()
        do {
            try VNImageRequestHandler(url: imageURL, options: [:]).perform([request])
        } catch {
            return .failure(code: OCRProtocol.codeDecodeFailed, message: "无法解码图片提取特征（Vision 执行失败）：\(error.localizedDescription)")
        }
        guard let observation = request.results?.first as? VNFeaturePrintObservation else {
            return .failure(code: OCRProtocol.codeDecodeFailed, message: "无法解码图片提取特征：Vision 未返回特征结果")
        }
        guard observation.elementType == .float, observation.elementCount > 0,
              observation.data.count == observation.elementCount * MemoryLayout<Float>.size else {
            return .failure(code: OCRProtocol.codeDecodeFailed, message: "图片特征数据类型或长度异常（elementType=\(observation.elementType.rawValue), elementCount=\(observation.elementCount), bytes=\(observation.data.count)）")
        }
        let values: [Float] = observation.data.withUnsafeBytes { Array($0.bindMemory(to: Float.self)) }
        guard let normalized = l2Normalized(values) else {
            return .failure(code: OCRProtocol.codeDecodeFailed, message: "图片特征为零向量，无法归一化")
        }
        return .embedReady(vector: normalized, modelKey: imageModelKey)
    }

    /// 解析统一文本嵌入模型（调用方须已持有 cache.lock）：优先简体中文统一空间，不可用时回退英文并切独立 modelKey。
    private static func resolveTextModelLocked() -> (NLContextualEmbedding, NLLanguage, String)? {
        if let zh = loadedModelLocked(for: .simplifiedChinese) {
            return (zh, .simplifiedChinese, textModelKey)
        }
        if let en = loadedModelLocked(for: .english) {
            return (en, .english, fallbackEnglishTextModelKey)
        }
        return nil
    }

    /// 取已加载（或首次加载并缓存）的语言模型（调用方须已持有 cache.lock）；资产不可用或加载失败返回 nil（不缓存失败结果，下次可重试）。
    private static func loadedModelLocked(for language: NLLanguage) -> NLContextualEmbedding? {
        if let cached = cache.models[language] {
            return cached
        }
        guard let model = NLContextualEmbedding(language: language), model.hasAvailableAssets else {
            return nil
        }
        do {
            try model.load()
        } catch {
            return nil
        }
        cache.models[language] = model
        return model
    }

    /// L2 归一化；零向量或非有限分量返回 nil。
    static func l2Normalized(_ vector: [Float]) -> [Float]? {
        var sumSq = 0.0
        for value in vector {
            guard value.isFinite else { return nil }
            sumSq += Double(value) * Double(value)
        }
        guard sumSq > 0 else { return nil }
        let scale = Float(1.0 / sumSq.squareRoot())
        return vector.map { $0 * scale }
    }
}

/// 已加载语言模型缓存盒：仅在 lock 保护下读写（Swift 6 并发检查下用引用盒承载可变缓存）。
private final class ModelCache: @unchecked Sendable {
    let lock = NSLock()
    var models: [NLLanguage: NLContextualEmbedding] = [:]
}
