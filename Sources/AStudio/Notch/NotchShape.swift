import SwiftUI

/// 绘制顶部刘海悬浮面板的轮廓：顶部左右各外翻凹弧耳翼（共宽 `+2 * earRadius`），底部圆润大圆角。
struct NotchShape: Shape {
    var topEarRadius: CGFloat
    var bottomCornerRadius: CGFloat

    var animatableData: AnimatablePair<CGFloat, CGFloat> {
        get { AnimatablePair(topEarRadius, bottomCornerRadius) }
        set {
            topEarRadius = newValue.first
            bottomCornerRadius = newValue.second
        }
    }

    func path(in rect: CGRect) -> Path {
        let ear = min(topEarRadius, rect.width / 8, rect.height / 4)
        let bottom = min(bottomCornerRadius, (rect.width - ear * 2) / 2, max(0, rect.height - ear))

        var path = Path()
        // 从左上耳翼最外端出发，顺时针勾勒整个刘海轮廓
        path.move(to: CGPoint(x: rect.minX, y: rect.minY))

        // 顶边平直横跨至右上耳翼最外端
        path.addLine(to: CGPoint(x: rect.maxX, y: rect.minY))

        // 右上外翻凹弧：从顶部外沿平滑向内向下过渡到主侧边
        path.addQuadCurve(
            to: CGPoint(x: rect.maxX - ear, y: rect.minY + ear),
            control: CGPoint(x: rect.maxX - ear, y: rect.minY)
        )

        // 右侧竖边
        path.addLine(to: CGPoint(x: rect.maxX - ear, y: rect.maxY - bottom))

        // 右下大圆角
        path.addArc(
            center: CGPoint(x: rect.maxX - ear - bottom, y: rect.maxY - bottom),
            radius: bottom,
            startAngle: .degrees(0),
            endAngle: .degrees(90),
            clockwise: false
        )

        // 底边
        path.addLine(to: CGPoint(x: rect.minX + ear + bottom, y: rect.maxY))

        // 左下大圆角
        path.addArc(
            center: CGPoint(x: rect.minX + ear + bottom, y: rect.maxY - bottom),
            radius: bottom,
            startAngle: .degrees(90),
            endAngle: .degrees(180),
            clockwise: false
        )

        // 左侧竖边
        path.addLine(to: CGPoint(x: rect.minX + ear, y: rect.minY + ear))

        // 左上外翻凹弧回到起点
        path.addQuadCurve(
            to: CGPoint(x: rect.minX, y: rect.minY),
            control: CGPoint(x: rect.minX + ear, y: rect.minY)
        )

        path.closeSubpath()
        return path
    }
}
