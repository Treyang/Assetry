import AssetryOCRCore
import Foundation

/// assetry-ocr-helper CLI 入口：
/// - `--check`：输出健康状态 JSON 并退出；
/// - 无位置参数：从 stdin 读一个 `OCRRequest` JSON，用 Apple Vision 识别并把 `OCRResponse` 写回 stdout。
@main
struct AssetryOCRHelperCLI {
    static func main() {
        let exitCode = OCRHelperCLI.run(arguments: Array(CommandLine.arguments.dropFirst()))
        Foundation.exit(exitCode)
    }
}
