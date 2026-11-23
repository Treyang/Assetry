import AppKit
import AStudioCore
import Foundation

/// astudio 应用入口：支持 `--check` 非阻塞自检与常规桌面 GUI 启动。
@main
struct AStudioMain {
    @MainActor
    static func main() {
        let options = LaunchOptions.parse()
        if options.isHealthCheck {
            let sampleCount = MockAssetFixtures.sampleItems().count
            print("\(AStudioMetadata.appName) \(AStudioMetadata.version) UI 原型健康自检通过（内置示例资产 \(sampleCount) 条）")
            return
        }

        let app = NSApplication.shared
        let coordinator = AppCoordinator(options: options)
        app.delegate = coordinator
        withExtendedLifetime(coordinator) {
            app.run()
        }
    }
}
