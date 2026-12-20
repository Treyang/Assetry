import Foundation
import NaturalLanguage
import Vision

/// 端侧语义嵌入：文本走简体中文统一空间（缺资产回退英文并切独立 model_key），图片走 Vision FeaturePrint。
public enum Embedder {
    public static let textModelKey = "swift:nl-contextual-zh-v1", fallbackEnglishTextModelKey = "swift:nl-contextual-en-v1", imageModelKey = "swift:vn-featureprint-v1"
    private static let cache = ModelCache()

    public static func embedText(_ text: String) -> OCRResponse {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return .failure(code: OCRProtocol.codeIO, message: "embed 文本请求缺少文本（text 为空）") }
        cache.lock.lock(); defer { cache.lock.unlock() }
        guard let (model, lang, key) = resolveTextModelLocked() else { return .failure(code: OCRProtocol.codeIO, message: "本地文本嵌入模型不可用：简体中文与英文模型资产均不在本机或加载失败") }
        let result: NLContextualEmbeddingResult
        do { result = try model.embeddingResult(for: trimmed, language: lang) }
        catch { return .failure(code: OCRProtocol.codeIO, message: "文本嵌入执行失败：\(error.localizedDescription)") }
        var sum: [Double] = [], n = 0
        result.enumerateTokenVectors(in: trimmed.startIndex..<trimmed.endIndex) { v, _ in
            if sum.isEmpty { sum = Array(repeating: 0, count: v.count) }
            for i in 0..<min(sum.count, v.count) { sum[i] += v[i] }
            n += 1; return true
        }
        guard n > 0, !sum.isEmpty else { return .failure(code: OCRProtocol.codeIO, message: "文本嵌入未产生任何子词向量") }
        guard let norm = l2Normalized(sum.map { Float($0 / Double(n)) }) else { return .failure(code: OCRProtocol.codeIO, message: "文本嵌入得到零向量，无法归一化") }
        return .embedReady(vector: norm, modelKey: key)
    }

    public static func embedImage(imageURL: URL) -> OCRResponse {
        if let err = OCRProtocol.checkReadableFile(imageURL, label: "图片文件") { return err }
        let req = VNGenerateImageFeaturePrintRequest()
        do { try VNImageRequestHandler(url: imageURL, options: [:]).perform([req]) }
        catch { return .failure(code: OCRProtocol.codeDecodeFailed, message: "无法解码图片提取特征：\(error.localizedDescription)") }
        guard let obs = req.results?.first as? VNFeaturePrintObservation, obs.elementType == .float, obs.elementCount > 0,
              obs.data.count == obs.elementCount * MemoryLayout<Float>.size else {
            return .failure(code: OCRProtocol.codeDecodeFailed, message: "无法解码图片提取特征或特征数据异常")
        }
        let vals: [Float] = obs.data.withUnsafeBytes { Array($0.bindMemory(to: Float.self)) }
        guard let norm = l2Normalized(vals) else { return .failure(code: OCRProtocol.codeDecodeFailed, message: "图片特征为零向量，无法归一化") }
        return .embedReady(vector: norm, modelKey: imageModelKey)
    }

    private static func resolveTextModelLocked() -> (NLContextualEmbedding, NLLanguage, String)? {
        if let zh = loadedModelLocked(for: .simplifiedChinese) { return (zh, .simplifiedChinese, textModelKey) }
        if let en = loadedModelLocked(for: .english) { return (en, .english, fallbackEnglishTextModelKey) }
        return nil
    }

    private static func loadedModelLocked(for lang: NLLanguage) -> NLContextualEmbedding? {
        if let cached = cache.models[lang] { return cached }
        guard let m = NLContextualEmbedding(language: lang), m.hasAvailableAssets, (try? m.load()) != nil else { return nil }
        cache.models[lang] = m; return m
    }

    static func l2Normalized(_ vector: [Float]) -> [Float]? {
        var sumSq = 0.0
        for v in vector { guard v.isFinite else { return nil }; sumSq += Double(v) * Double(v) }
        guard sumSq > 0 else { return nil }
        let s = Float(1.0 / sumSq.squareRoot()); return vector.map { $0 * s }
    }
}

private final class ModelCache: @unchecked Sendable { let lock = NSLock(); var models: [NLLanguage: NLContextualEmbedding] = [:] }
