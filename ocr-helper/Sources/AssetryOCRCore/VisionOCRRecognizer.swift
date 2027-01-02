import Foundation
import Vision

public struct OCRResponse: Codable, Equatable, Sendable {
    public let status: String
    public let text: String?, error: String?, code: String?, id: UInt64?, proto: Int?, pid: Int32?, vector: [Float]?, dim: Int?, modelKey: String?
    public init(status: String, text: String? = nil, error: String? = nil, code: String? = nil, id: UInt64? = nil, proto: Int? = nil, pid: Int32? = nil, vector: [Float]? = nil, dim: Int? = nil, modelKey: String? = nil) {
        self.status = status; self.text = text; self.error = error; self.code = code; self.id = id; self.proto = proto; self.pid = pid; self.vector = vector; self.dim = dim; self.modelKey = modelKey
    }
    private enum CodingKeys: String, CodingKey { case status, text, error, code, id, proto, pid, vector, dim, modelKey = "model_key" }
    public func withID(_ requestID: UInt64?) -> OCRResponse {
        OCRResponse(status: status, text: text, error: error, code: code, id: requestID, proto: proto, pid: pid, vector: vector, dim: dim, modelKey: modelKey)
    }
    public static func ready(text: String) -> OCRResponse { OCRResponse(status: "ready", text: text) }
    public static func noText() -> OCRResponse { OCRResponse(status: "no_text") }
    public static func failure(code: String, message: String) -> OCRResponse { OCRResponse(status: "error", error: message, code: code) }
    public static func embedReady(vector: [Float], modelKey: String) -> OCRResponse { OCRResponse(status: "ready", vector: vector, dim: vector.count, modelKey: modelKey) }
}

public struct OCRTextBlock: Equatable, Sendable {
    public let text: String
    public let minX: Double
    public let minY: Double
    public let maxX: Double
    public let maxY: Double

    public init(text: String, minX: Double, minY: Double, maxX: Double, maxY: Double) {
        self.text = text
        self.minX = minX
        self.minY = minY
        self.maxX = maxX
        self.maxY = maxY
    }

    var width: Double { max(0, maxX - minX) }
    var height: Double { max(0, maxY - minY) }
    var midY: Double { (minY + maxY) * 0.5 }
}

public enum VisionOCRRecognizer {
    public static func recognize(imageURL: URL) -> OCRResponse {
        if let err = OCRProtocol.checkReadableFile(imageURL, label: "图片文件") { return err }
        let req = VNRecognizeTextRequest()
        req.recognitionLevel = .accurate; req.usesLanguageCorrection = true; req.recognitionLanguages = ["zh-Hans", "en-US"]
        do { try VNImageRequestHandler(url: imageURL, options: [:]).perform([req]) }
        catch { return .failure(code: OCRProtocol.codeDecodeFailed, message: "无法解码图片（Vision 识别执行失败）：\(error.localizedDescription)") }
        let blocks: [OCRTextBlock] = (req.results ?? []).compactMap { obs in
            guard let raw = obs.topCandidates(1).first?.string else { return nil }
            let text = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !text.isEmpty else { return nil }
            let box = obs.boundingBox
            return OCRTextBlock(
                text: text,
                minX: Double(box.minX),
                minY: Double(box.minY),
                maxX: Double(box.maxX),
                maxY: Double(box.maxY)
            )
        }
        let formatted = reflowBlocks(blocks)
        return formatted.isEmpty ? .noText() : .ready(text: formatted)
    }

    /// 按 Vision 几何坐标二次排版：同行片段拼接、段内视觉折行合并为连续正文，保留分段/标题/列表结构。
    public static func reflowBlocks(_ rawBlocks: [OCRTextBlock]) -> String {
        let cleaned = rawBlocks.compactMap { b -> OCRTextBlock? in
            let t = b.text.trimmingCharacters(in: .whitespacesAndNewlines)
            return t.isEmpty ? nil : OCRTextBlock(text: t, minX: b.minX, minY: b.minY, maxX: b.maxX, maxY: b.maxY)
        }
        guard !cleaned.isEmpty else { return "" }
        if cleaned.count == 1 { return cleaned[0].text }

        // 1) 按纵轴自上而下排序（Vision 坐标原点在左下，midY 越大越靠上）
        let sorted = cleaned.sorted { a, b in
            if abs(a.midY - b.midY) > 0.0001 { return a.midY > b.midY }
            return a.minX < b.minX
        }

        // 2) 将垂直高度大幅重合的碎片归并到同一视觉行
        var rowGroups: [[OCRTextBlock]] = []
        for block in sorted {
            if let idx = rowGroups.firstIndex(where: { group in
                let ref = group[0]
                let minH = max(min(ref.height, block.height), 0.001)
                let overlap = min(ref.maxY, block.maxY) - max(ref.minY, block.minY)
                return overlap >= minH * 0.45 || abs(ref.midY - block.midY) <= minH * 0.45
            }) {
                rowGroups[idx].append(block)
            } else {
                rowGroups.append([block])
            }
        }

        // 3) 行内按 minX 从左到右拼接为视觉行
        let lines: [OCRTextBlock] = rowGroups.map { group in
            let ordered = group.sorted { $0.minX < $1.minX }
            var mergedText = ordered[0].text
            var minX = ordered[0].minX
            var minY = ordered[0].minY
            var maxX = ordered[0].maxX
            var maxY = ordered[0].maxY
            for i in 1..<ordered.count {
                let prev = ordered[i - 1]
                let curr = ordered[i]
                let lineH = max(prev.height, curr.height, 0.001)
                let hGap = curr.minX - prev.maxX
                if hGap > lineH * 2.2 {
                    mergedText += "  " + curr.text
                } else if hGap < lineH * 0.45 && (endsWithCJKOrFullwidth(mergedText) || startsWithCJKOrFullwidth(curr.text)) {
                    mergedText += curr.text
                } else {
                    mergedText = joinInlineFragments(mergedText, curr.text)
                }
                minX = min(minX, curr.minX)
                minY = min(minY, curr.minY)
                maxX = max(maxX, curr.maxX)
                maxY = max(maxY, curr.maxY)
            }
            return OCRTextBlock(text: mergedText, minX: minX, minY: minY, maxX: maxX, maxY: maxY)
        }.sorted { a, b in
            if abs(a.midY - b.midY) > 0.0001 { return a.midY > b.midY }
            return a.minX < b.minX
        }

        guard lines.count > 1 else { return lines[0].text }

        // 4) 估算正文典型行高与左右边界
        let heights = lines.map { max($0.height, 0.001) }.sorted()
        let medianH = heights[heights.count / 2]
        let maxW = lines.map(\.width).max() ?? 0.01
        let bodyCandidates = lines.filter { $0.width >= maxW * 0.35 }
        let sampleLines = bodyCandidates.isEmpty ? lines : bodyCandidates
        let sortedLefts = sampleLines.map(\.minX).sorted()
        let sortedRights = sampleLines.map(\.maxX).sorted()
        let bodyLeft = sortedLefts[min(sortedLefts.count - 1, sortedLefts.count / 4)]
        let bodyRight = sortedRights[min(sortedRights.count - 1, (sortedRights.count * 4) / 5)]
        let bodyWidth = max(bodyRight - bodyLeft, 0.01)

        // 5) 逐行判定：合并折行、单换行（列表连续项）或空行分段
        var pieces: [(text: String, sepBefore: String)] = [(lines[0].text, "")]
        for i in 1..<lines.count {
            let prev = lines[i - 1]
            let curr = lines[i]
            let gap = prev.minY - curr.maxY
            let lineH = max(prev.height, curr.height, 0.001)
            let minH = max(min(prev.height, curr.height), 0.001)
            let sizeRatio = lineH / minH

            let largeGap = gap > lineH * 0.75
            let moderateGapWithStop = gap > lineH * 0.52 && endsWithSentenceStop(prev.text)
            let fontSizeJump = sizeRatio > 1.38
            let currStruct = startsStructuralLine(curr.text)
            let prevStruct = startsStructuralLine(prev.text)
            let prevEndsColon = prev.text.hasSuffix(":") || prev.text.hasSuffix("：")
            let prevWasIndented = (prev.minX - bodyLeft) > medianH * 0.85
            let currAlignedToBody = abs(curr.minX - bodyLeft) <= medianH * 0.65
            let currIndented = (curr.minX - prev.minX) > medianH * 1.15 && curr.minX > bodyLeft + medianH * 0.85
            let columnJump = abs(curr.minX - prev.minX) > 0.25 && !(prevWasIndented && currAlignedToBody)
            let prevShortEnd = endsWithSentenceStop(prev.text) && (bodyRight - prev.maxX > medianH * 1.8 || prev.width < bodyWidth * 0.80)
            let prevStandaloneHeading = bodyWidth > 0.15 && prev.width < bodyWidth * 0.52 && !endsWithContinuationPunct(prev.text)

            if currStruct {
                let sep = (prevStruct || prevEndsColon) && !largeGap ? "\n" : "\n\n"
                pieces.append((curr.text, sep))
            } else if prevEndsColon {
                pieces.append((curr.text, largeGap ? "\n\n" : "\n"))
            } else if largeGap || moderateGapWithStop || fontSizeJump || currIndented || columnJump || prevShortEnd || prevStandaloneHeading || (prevStruct && prev.width < bodyWidth * 0.72) {
                pieces.append((curr.text, "\n\n"))
            } else {
                pieces[pieces.count - 1].text = joinWrappedLines(pieces[pieces.count - 1].text, curr.text)
            }
        }

        return pieces.enumerated().map { idx, part in idx == 0 ? part.text : part.sepBefore + part.text }.joined()
    }

    private static func isCJKOrFullwidth(_ scalar: UnicodeScalar) -> Bool {
        let v = scalar.value
        return (0x3000...0x303F).contains(v)
            || (0x3040...0x30FF).contains(v)
            || (0x3400...0x9FFF).contains(v)
            || (0xF900...0xFAFF).contains(v)
            || (0xFF00...0xFFEF).contains(v)
    }

    private static func endsWithCJKOrFullwidth(_ s: String) -> Bool {
        guard let last = s.unicodeScalars.last else { return false }
        return isCJKOrFullwidth(last)
    }

    private static func startsWithCJKOrFullwidth(_ s: String) -> Bool {
        guard let first = s.unicodeScalars.first else { return false }
        return isCJKOrFullwidth(first)
    }

    private static func startsWithClosingPunct(_ s: String) -> Bool {
        guard let first = s.first else { return false }
        return ",.;:!?%)）]】}，。！？；：、》』」”’".contains(first)
    }

    private static func joinInlineFragments(_ left: String, _ right: String) -> String {
        if startsWithClosingPunct(right) || endsWithCJKOrFullwidth(left) || startsWithCJKOrFullwidth(right) {
            return left + right
        }
        return left + " " + right
    }

    private static func joinWrappedLines(_ prev: String, _ next: String) -> String {
        if prev.hasSuffix("-"),
           prev.count >= 2,
           let beforeHyphen = prev.dropLast().last,
           beforeHyphen.isASCII && beforeHyphen.isLetter,
           let nextFirst = next.first,
           nextFirst.isASCII && nextFirst.isLowercase {
            return String(prev.dropLast()) + next
        }
        return joinInlineFragments(prev, next)
    }

    private static func endsWithSentenceStop(_ s: String) -> Bool {
        var trimmed = s.trimmingCharacters(in: .whitespaces)
        while let last = trimmed.last, "」』》）】”’\"'])".contains(last) {
            trimmed.removeLast()
        }
        guard let last = trimmed.last else { return false }
        return "。！？!?….".contains(last)
    }

    private static func endsWithContinuationPunct(_ s: String) -> Bool {
        guard let last = s.trimmingCharacters(in: .whitespaces).last else { return false }
        return ",，、；;-—".contains(last)
    }

    private static func startsStructuralLine(_ s: String) -> Bool {
        let t = s.trimmingCharacters(in: .whitespaces)
        guard !t.isEmpty else { return false }
        let prefixes = ["- ", "* ", "• ", "· ", "▪ ", "▫ ", "— ", "– ", "> ", "#", "@", "http://", "https://"]
        if prefixes.contains(where: { t.hasPrefix($0) }) { return true }
        if t.range(of: #"^(?:\d{1,3}[.、)）]\s*|[（(][一二三四五六七八九十\da-zA-Z]{1,3}[)）]\s*|[一二三四五六七八九十]{1,3}[、.．]\s*|第[一二三四五六七八九十\d]+[章节条款篇部分]|\d{1,2}:\d{2}\b|\d{4}[-/.年]\d{1,2})"#, options: .regularExpression) != nil {
            return true
        }
        return false
    }
}
