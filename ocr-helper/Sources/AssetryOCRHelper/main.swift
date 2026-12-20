import AssetryOCRCore
import Foundation

@main
struct AssetryOCRHelperCLI {
    static func main() { Foundation.exit(OCRHelperCLI.run(arguments: Array(CommandLine.arguments.dropFirst()))) }
}
