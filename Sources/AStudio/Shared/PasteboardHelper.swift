import AppKit
import AStudioCore
import Foundation
import UniformTypeIdentifiers

/// 集中封装系统剪贴板解析与卡片向外拖拽的负载生成，避免刘海与主窗口重复实现。
@MainActor
enum PasteboardHelper {
    /// 读取当前系统剪贴板并收敛为适合 `LibraryStore.ingestClipboardContent` 处理的结构。
    static func readGeneralPasteboard() -> (text: String?, imageURL: URL?, hasUnsupportedOrEmpty: Bool) {
        let pasteboard = NSPasteboard.general

        // 1. 优先识别在 Finder 复制的文件 URL
        if let fileURLs = pasteboard.readObjects(
            forClasses: [NSURL.self],
            options: [.urlReadingFileURLsOnly: true]
        ) as? [URL],
           let firstFile = fileURLs.first {
            return (nil, firstFile, false)
        }

        // 2. 若剪贴板直接存有截图/位图数据，先落到系统临时文件以便展示真实图片缩略图与拖出
        if let image = NSImage(pasteboard: pasteboard),
           let tempImageURL = writeTemporaryPNG(from: image) {
            return (nil, tempImageURL, false)
        }

        // 3. 纯文本或网页链接
        if let str = pasteboard.string(forType: .string) {
            let trimmed = str.trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmed.isEmpty {
                return (trimmed, nil, false)
            }
        }

        if let urlStr = pasteboard.string(forType: .URL) {
            let trimmed = urlStr.trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmed.isEmpty {
                return (trimmed, nil, false)
            }
        }

        return (nil, nil, true)
    }

    /// 构造供 `.onDrag` 向 Finder、Notion、浏览器或聊天软件拖出复用的 `NSItemProvider`。
    static func makeItemProvider(for item: AssetItem) -> NSItemProvider {
        if let localURL = item.localFileURL,
           FileManager.default.fileExists(atPath: localURL.path) {
            return NSItemProvider(contentsOf: localURL) ?? NSItemProvider(object: localURL as NSURL)
        }

        if item.kind == .link,
           let source = item.sourceURL,
           let url = URL(string: source) {
            let provider = NSItemProvider(object: url as NSURL)
            provider.suggestedName = item.title
            return provider
        }

        let payload = item.note.isEmpty ? item.title : item.note
        let provider = NSItemProvider(object: payload as NSString)
        provider.suggestedName = item.title
        return provider
    }

    /// 从拖放 `NSDraggingInfo` 中提取所有文件 URL 与纯文本/网页链接。
    static func extractPayloads(from draggingInfo: NSDraggingInfo) -> (fileURLs: [URL], texts: [String]) {
        let pb = draggingInfo.draggingPasteboard
        var fileURLs: [URL] = []
        var texts: [String] = []

        if let urls = pb.readObjects(
            forClasses: [NSURL.self],
            options: [.urlReadingFileURLsOnly: true]
        ) as? [URL] {
            fileURLs.append(contentsOf: urls)
        }

        if fileURLs.isEmpty {
            if let urls = pb.readObjects(forClasses: [NSURL.self], options: nil) as? [URL] {
                for url in urls where !url.isFileURL {
                    texts.append(url.absoluteString)
                }
            }
            if texts.isEmpty,
               let text = pb.string(forType: .string)?.trimmingCharacters(in: .whitespacesAndNewlines),
               !text.isEmpty {
                texts.append(text)
            }
        }

        return (fileURLs, texts)
    }

    private static func writeTemporaryPNG(from image: NSImage) -> URL? {
        guard let tiffData = image.tiffRepresentation,
              let bitmap = NSBitmapImageRep(data: tiffData),
              let pngData = bitmap.representation(using: .png, properties: [:]) else {
            return nil
        }
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("astudio-paste-cache", isDirectory: true)
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let formatter = DateFormatter()
        formatter.dateFormat = "HHmmss-SSS"
        let filename = "剪贴板截图-\(formatter.string(from: Date())).png"
        let targetURL = dir.appendingPathComponent(filename)
        do {
            try pngData.write(to: targetURL, options: .atomic)
            return targetURL
        } catch {
            return nil
        }
    }
}
