import AStudioOCRCore
import Foundation

/// astudio-ocr-helper CLI 入口：
/// - `--check`：输出健康状态 JSON 并退出；
/// - `<image-path>`：调用 Apple Vision 识别文字并输出 JSON 到 stdout。
@main
struct AStudioOCRHelperCLI {
    static func main() {
        let args = Array(CommandLine.arguments.dropFirst())
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.withoutEscapingSlashes]

        func emit(_ response: OCRResponse, exitCode: Int32 = 0) -> Never {
            if let data = try? encoder.encode(response),
               let json = String(data: data, encoding: .utf8) {
                print(json)
            }
            Foundation.exit(exitCode)
        }

        if args.contains("--check") {
            emit(OCRResponse(status: "ready", text: "astudio-ocr-helper vision ok"))
        }

        guard let imagePath = args.first, !imagePath.isEmpty else {
            emit(OCRResponse(status: "error", error: "用法：astudio-ocr-helper [--check | <image-path>]"), exitCode: 2)
        }

        let response = VisionOCRRecognizer.recognize(imageURL: URL(fileURLWithPath: imagePath))
        emit(response, exitCode: response.status == "error" ? 1 : 0)
    }
}
