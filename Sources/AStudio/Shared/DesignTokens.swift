import AppKit
import SwiftUI

/// 集中管理从 `docs/references/refto-spec.md` 实测并收敛出的视觉尺寸与配色 Token。
enum DesignTokens {
    // MARK: - 顶部刘海尺寸与配色

    static let pillWidth: CGFloat = 60
    static let pillHeight: CGFloat = 5
    static let pillColor = Color(red: 70.0 / 255.0, green: 70.0 / 255.0, blue: 70.0 / 255.0, opacity: 140.0 / 255.0)

    static let notchExpandedWidth: CGFloat = 680
    static let notchExpandedHeight: CGFloat = 252
    static let notchEarRadius: CGFloat = 6
    static let notchBottomRadius: CGFloat = 26
    static let notchCanvasWidth: CGFloat = 760
    static let notchCanvasHeight: CGFloat = 340
    static let notchCollapsedHotzoneSize = CGSize(width: 160, height: 18)

    static let notchDropWidth: CGFloat = 612
    static let notchDropHeight: CGFloat = 186
    static let notchOrganizeWidth: CGFloat = 560
    static let notchOrganizeHeight: CGFloat = 74

    static let notchHoverDelaySeconds: TimeInterval = 0.20

    static let notchBackground = Color.black
    static let notchCardFill = Color(hex: "#141414")
    static let notchSearchAccent = Color(hex: "#2BB3A3")

    // MARK: - 主窗口尺寸与配色（浅色极简美学）

    static let mainWindowSize = NSSize(width: 1100, height: 720)
    static let mainWindowMinSize = NSSize(width: 860, height: 560)
    static let sidebarWidth: CGFloat = 200
    static let toolbarHeight: CGFloat = 52
    static let inspectorWidth: CGFloat = 296

    static let mainCanvasWhite = Color.white
    static let sidebarSurface = Color(hex: "#F7F7F7")
    static let sidebarDivider = Color(hex: "#EEEEEE")
    static let inspectorBorder = Color(hex: "#F0F0F0")
    static let selectionTeal = Color(hex: "#0D9384")
    static let subtleText = Color(hex: "#6B7280")
    static let primaryText = Color(hex: "#111827")
    static let cardSurface = Color(hex: "#FAFAFA")
}

extension Color {
    /// 从 `#RRGGBB` 十六进制字符串构造 SwiftUI 颜色。
    init(hex: String, opacity: Double = 1.0) {
        let cleaned = hex.trimmingCharacters(in: CharacterSet.alphanumerics.inverted)
        var value: UInt64 = 0
        Scanner(string: cleaned).scanHexInt64(&value)
        let r = Double((value >> 16) & 0xFF) / 255.0
        let g = Double((value >> 8) & 0xFF) / 255.0
        let b = Double(value & 0xFF) / 255.0
        self.init(.sRGB, red: r, green: g, blue: b, opacity: opacity)
    }
}
