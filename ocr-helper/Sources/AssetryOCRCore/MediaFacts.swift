import Foundation
import ImageIO
import Vision
import AVFoundation
import Synchronization

// 仅写入可重建的本地检索属性，不读取定位或修改原始资源。
struct MediaFacts: Encodable {
    private static let sharedEncoder = JSONEncoder()
    private static let zhLabels: [String: String] = ["tree":"树 树木", "forest":"森林 树", "plant":"植物", "flower":"花", "sky":"天空", "cat":"猫", "dog":"狗", "mountain":"山", "water":"水", "beach":"海滩", "ocean":"海洋", "building":"建筑", "city":"城市", "food":"食物", "person":"人物", "animal":"动物", "art":"艺术", "drawing":"绘画", "illustration":"插画", "screenshot":"截图 界面", "document":"文档", "car":"汽车", "bird":"鸟", "landscape":"风景"]
    var width = 0, height = 0
    var seconds = 0.0
    var labels = ""
    var warning = ""

    static func read(_ url: URL, image: Bool) -> OCRResponse {
        if let err = OCRProtocol.checkReadableFile(url, label: "媒体") { return err }
        do {
            let facts: MediaFacts
            if image {
                facts = try imageFacts(url)
            } else {
                let signal = DispatchSemaphore(value: 0)
                let result = Mutex<Result<MediaFacts, Error>?>(nil)
                let task = Task.detached {
                    defer { signal.signal() }
                    do {
                        let asset = AVURLAsset(url: url, options: [AVURLAssetAllowsCellularAccessKey: false])
                        var info = MediaFacts()
                        let duration = try await asset.load(.duration).seconds
                        if duration.isFinite && duration > 0 { info.seconds = duration }
                        if let track = try await asset.loadTracks(withMediaType: .video).first {
                            let (size, transform) = try await track.load(.naturalSize, .preferredTransform)
                            let display = size.applying(transform)
                            if display.width.isFinite, display.height.isFinite, abs(display.width) < 1000000, abs(display.height) < 1000000 {
                                info.width = Int(abs(display.width).rounded())
                                info.height = Int(abs(display.height).rounded())
                            }
                        }
                        result.withLock { $0 = .success(info) }
                    } catch { result.withLock { $0 = .failure(error) } }
                }
                guard signal.wait(timeout: .now() + 10) == .success, let completed = result.withLock({ $0 }) else {
                    task.cancel()
                    return .failure(code: OCRProtocol.codeTimeout, message: "读取媒体属性超时")
                }
                facts = try completed.get()
            }
            return .ready(text: String(decoding: try sharedEncoder.encode(facts), as: UTF8.self))
        } catch { return .failure(code: OCRProtocol.codeDecodeFailed, message: "读取媒体属性失败：\(error.localizedDescription)") }
    }

    static func imageFacts(_ url: URL) throws -> MediaFacts {
        guard let src = CGImageSourceCreateWithURL(url as CFURL, nil),
              let fields = CGImageSourceCopyPropertiesAtIndex(src, 0, nil) as? [String: Any],
              let w = fields[kCGImagePropertyPixelWidth as String] as? Int,
              let h = fields[kCGImagePropertyPixelHeight as String] as? Int else { throw CocoaError(.fileReadCorruptFile) }
        let swapped = (5...8).contains(fields[kCGImagePropertyOrientation as String] as? Int ?? 1)
        var info = MediaFacts(width: swapped ? h : w, height: swapped ? w : h)
        let request = VNClassifyImageRequest()
        do {
            try VNImageRequestHandler(url: url).perform([request])
            let words = (request.results ?? []).filter { $0.confidence >= 0.45 }.prefix(12).map { $0.identifier }
            info.labels = words.map { $0 + " " + (zhLabels[$0.lowercased()] ?? "") }.joined(separator: " ")
        } catch { info.warning = "画面分类失败：\(error.localizedDescription)" }
        return info
    }
}
