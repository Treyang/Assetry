import AppKit
import AStudioCore
import SwiftUI

/// 统一的资产缩略图/视觉卡片渲染视图：优先读取真实磁盘图像，缺省时用高质感矢量参考图形呈现 8 种 Mock 样式。
struct AssetThumbnailView: View {
    let item: AssetItem
    var compact: Bool = false

    var body: some View {
        ZStack {
            if item.fileHealth.isMissing {
                missingOriginalPlaceholder
            } else if let fileURL = item.localFileURL,
                      let nsImage = NSImage(contentsOf: fileURL) {
                Image(nsImage: nsImage)
                    .resizable()
                    .scaledToFill()
            } else {
                syntheticArtwork
            }

            if item.ocrStatus == .processing && !compact {
                VStack {
                    HStack {
                        Spacer()
                        HStack(spacing: 4) {
                            ProgressView()
                                .controlSize(.mini)
                                .tint(.white)
                            Text("OCR 识字中")
                                .font(.system(size: 10, weight: .medium))
                                .foregroundStyle(.white)
                        }
                        .padding(.horizontal, 7)
                        .padding(.vertical, 4)
                        .background(Color.black.opacity(0.68), in: Capsule())
                    }
                    Spacer()
                }
                .padding(8)
            }
        }
        .clipped()
    }

    private var missingOriginalPlaceholder: some View {
        ZStack {
            LinearGradient(
                colors: [Color(hex: "#FEF2F2"), Color(hex: "#FEE2E2")],
                startPoint: .topLeading,
                endPoint: .bottomTrailing
            )
            VStack(spacing: compact ? 4 : 8) {
                Image(systemName: "photo.badge.exclamationmark")
                    .font(.system(size: compact ? 16 : 24, weight: .medium))
                    .foregroundStyle(Color(hex: "#DC2626"))
                if !compact {
                    Text("原文件缺失")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(Color(hex: "#991B1B"))
                    Text("已保留备注与 OCR 文字，点右侧重连")
                        .font(.system(size: 10.5))
                        .foregroundStyle(Color(hex: "#B91C1C"))
                        .multilineTextAlignment(.center)
                        .padding(.horizontal, 12)
                }
            }
        }
    }

    @ViewBuilder
    private var syntheticArtwork: some View {
        switch item.mockVisualStyle {
        case .darkNotchMock:
            darkNotchArtwork
        case .architectureDiagram:
            architectureArtwork
        case .dataChart:
            chartArtwork
        case .warmPhotography:
            warmPhotoArtwork
        case .typographicQuote:
            typographicQuoteArtwork
        case .editorialPoster:
            editorialPosterArtwork
        case .codeSnippetShot:
            codeSnippetArtwork
        case .uiWireframe:
            linkPreviewArtwork
        }
    }

    private var darkNotchArtwork: some View {
        ZStack {
            LinearGradient(
                colors: [Color(hex: "#0F172A"), Color(hex: "#1E293B")],
                startPoint: .top,
                endPoint: .bottom
            )
            VStack(spacing: 0) {
                RoundedRectangle(cornerRadius: compact ? 6 : 12)
                    .fill(Color.black)
                    .frame(width: compact ? 68 : 176, height: compact ? 28 : 68)
                    .overlay(
                        VStack(spacing: compact ? 3 : 6) {
                            HStack(spacing: 4) {
                                Circle().fill(Color(hex: "#2BB3A3")).frame(width: 5, height: 5)
                                RoundedRectangle(cornerRadius: 2).fill(Color.white.opacity(0.35)).frame(width: compact ? 26 : 64, height: 4)
                                Spacer()
                            }
                            HStack(spacing: 4) {
                                ForEach(0..<3, id: \.self) { _ in
                                    RoundedRectangle(cornerRadius: 4)
                                        .fill(Color(hex: "#1A1A1A"))
                                        .frame(height: compact ? 10 : 24)
                                }
                            }
                        }
                        .padding(compact ? 4 : 8)
                    )
                    .shadow(color: Color(hex: "#2BB3A3").opacity(0.28), radius: 8, y: 3)
                Spacer()
                if !compact {
                    HStack {
                        Text("680 × 252 pt · 200 ms")
                            .font(.system(size: 10, design: .monospaced))
                            .foregroundStyle(Color.white.opacity(0.75))
                        Spacer()
                    }
                    .padding(10)
                }
            }
            .padding(.top, compact ? 4 : 10)
        }
    }

    private var architectureArtwork: some View {
        ZStack {
            Color(hex: "#F8FAFC")
            VStack(spacing: compact ? 5 : 10) {
                RoundedRectangle(cornerRadius: 6)
                    .fill(Color(hex: "#E2E8F0"))
                    .frame(height: compact ? 14 : 28)
                    .overlay(
                        Text(compact ? "API" : "Task Scheduler")
                            .font(.system(size: compact ? 8 : 10.5, weight: .semibold, design: .monospaced))
                            .foregroundStyle(Color(hex: "#0F172A"))
                    )
                Image(systemName: "arrow.down")
                    .font(.system(size: compact ? 8 : 11))
                    .foregroundStyle(Color(hex: "#0D9384"))
                HStack(spacing: compact ? 4 : 8) {
                    ForEach(["Lock", "Retry", "WAL"], id: \.self) { label in
                        RoundedRectangle(cornerRadius: 6)
                            .fill(Color.white)
                            .overlay(
                                RoundedRectangle(cornerRadius: 6)
                                    .stroke(Color(hex: "#0D9384").opacity(0.5), lineWidth: 1)
                            )
                            .frame(height: compact ? 22 : 44)
                            .overlay(
                                Text(label)
                                    .font(.system(size: compact ? 8 : 10, weight: .medium, design: .monospaced))
                                    .foregroundStyle(Color(hex: "#0F172A"))
                            )
                    }
                }
                if !compact {
                    RoundedRectangle(cornerRadius: 6)
                        .fill(Color(hex: "#0D9384").opacity(0.12))
                        .frame(height: 28)
                        .overlay(
                            Text("astudio.sqlite · FTS5")
                                .font(.system(size: 10, weight: .semibold, design: .monospaced))
                                .foregroundStyle(Color(hex: "#0D9384"))
                        )
                }
            }
            .padding(compact ? 6 : 14)
        }
    }

    private var chartArtwork: some View {
        ZStack {
            Color(hex: "#F8FAFC")
            VStack(alignment: .leading, spacing: compact ? 4 : 8) {
                if !compact {
                    Text("Ablation Study · F1 (%)")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(Color(hex: "#1E293B"))
                }
                HStack(alignment: .bottom, spacing: compact ? 4 : 10) {
                    chartBar(ratio: 0.56, label: "Base", color: Color(hex: "#CBD5E1"))
                    chartBar(ratio: 0.72, label: "+OCR", color: Color(hex: "#93C5FD"))
                    chartBar(ratio: 0.84, label: "+FTS", color: Color(hex: "#3B82F6"))
                    chartBar(ratio: 0.96, label: "Ours", color: Color(hex: "#0D9384"))
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .bottom)
            }
            .padding(compact ? 6 : 14)
        }
    }

    private func chartBar(ratio: CGFloat, label: String, color: Color) -> some View {
        VStack(spacing: 3) {
            GeometryReader { geo in
                VStack {
                    Spacer(minLength: 0)
                    RoundedRectangle(cornerRadius: compact ? 2 : 4)
                        .fill(color)
                        .frame(height: max(8, geo.size.height * ratio))
                }
            }
            if !compact {
                Text(label)
                    .font(.system(size: 9.5, design: .monospaced))
                    .foregroundStyle(Color(hex: "#64748B"))
            }
        }
    }

    private var warmPhotoArtwork: some View {
        ZStack {
            LinearGradient(
                colors: [Color(hex: "#FDE68A"), Color(hex: "#F59E0B"), Color(hex: "#92400E")],
                startPoint: .topLeading,
                endPoint: .bottomTrailing
            )
            Circle()
                .fill(Color.white.opacity(0.28))
                .frame(width: compact ? 36 : 96, height: compact ? 36 : 96)
                .offset(x: compact ? -10 : -28, y: compact ? -10 : -36)
            VStack {
                Spacer()
                RoundedRectangle(cornerRadius: 0)
                    .fill(Color(hex: "#78350F").opacity(0.55))
                    .frame(height: compact ? 18 : 52)
                    .overlay(
                        HStack {
                            if !compact {
                                Text("RAW · 35mm f/2.0")
                                    .font(.system(size: 10, design: .monospaced))
                                    .foregroundStyle(.white.opacity(0.85))
                            }
                            Spacer()
                        }
                        .padding(.horizontal, 10)
                    )
            }
        }
    }

    private var typographicQuoteArtwork: some View {
        ZStack(alignment: .topLeading) {
            Color(hex: "#FAFAF9")
            VStack(alignment: .leading, spacing: compact ? 3 : 7) {
                HStack {
                    Image(systemName: "text.quote")
                        .font(.system(size: compact ? 10 : 13, weight: .semibold))
                        .foregroundStyle(Color(hex: item.accentHex))
                    Spacer()
                    if !compact {
                        Text("PROMPT")
                            .font(.system(size: 9.5, weight: .bold, design: .monospaced))
                            .foregroundStyle(Color(hex: item.accentHex))
                            .padding(.horizontal, 6)
                            .padding(.vertical, 2)
                            .background(Color(hex: item.accentHex).opacity(0.12), in: Capsule())
                    }
                }
                Text(item.note.isEmpty ? item.title : item.note)
                    .font(.system(size: compact ? 9 : 11.5, weight: .regular))
                    .foregroundStyle(Color(hex: "#1F2937"))
                    .lineSpacing(compact ? 1 : 3)
                    .lineLimit(compact ? 3 : 6)
                Spacer(minLength: 0)
            }
            .padding(compact ? 6 : 14)
        }
    }

    private var editorialPosterArtwork: some View {
        ZStack {
            Color(hex: "#18181B")
            VStack(alignment: .leading, spacing: compact ? 4 : 10) {
                HStack {
                    Circle()
                        .fill(Color(hex: "#DC2626"))
                        .frame(width: compact ? 12 : 28, height: compact ? 12 : 28)
                    Spacer()
                    if !compact {
                        Text("09")
                            .font(.system(size: 12, weight: .bold, design: .monospaced))
                            .foregroundStyle(.white.opacity(0.65))
                    }
                }
                Spacer()
                Text("SWISS\nGRID")
                    .font(.system(size: compact ? 12 : 24, weight: .black))
                    .foregroundStyle(.white)
                    .lineSpacing(-2)
                if !compact {
                    Rectangle()
                        .fill(Color.white.opacity(0.28))
                        .frame(height: 1)
                    Text("MARGIN 24PT · 12 COL")
                        .font(.system(size: 9, design: .monospaced))
                        .foregroundStyle(.white.opacity(0.65))
                }
            }
            .padding(compact ? 6 : 14)
        }
    }

    private var codeSnippetArtwork: some View {
        ZStack(alignment: .topLeading) {
            Color(hex: "#0F172A")
            VStack(alignment: .leading, spacing: compact ? 2 : 5) {
                HStack(spacing: 4) {
                    Circle().fill(Color(hex: "#EF4444")).frame(width: 5, height: 5)
                    Circle().fill(Color(hex: "#F59E0B")).frame(width: 5, height: 5)
                    Circle().fill(Color(hex: "#10B981")).frame(width: 5, height: 5)
                }
                Text("CREATE VIRTUAL TABLE items_fts\nUSING fts5(title, note, ocr,\n  tokenize='unicode61');")
                    .font(.system(size: compact ? 7.5 : 10.5, design: .monospaced))
                    .foregroundStyle(Color(hex: "#A7F3D0"))
                    .lineLimit(compact ? 3 : 6)
                Spacer(minLength: 0)
            }
            .padding(compact ? 6 : 12)
        }
    }

    private var linkPreviewArtwork: some View {
        ZStack(alignment: .topLeading) {
            LinearGradient(
                colors: [Color(hex: "#EFF6FF"), Color(hex: "#FFFFFF")],
                startPoint: .topLeading,
                endPoint: .bottomTrailing
            )
            VStack(alignment: .leading, spacing: compact ? 4 : 8) {
                HStack(spacing: 5) {
                    Image(systemName: "globe")
                        .font(.system(size: compact ? 9 : 12, weight: .semibold))
                        .foregroundStyle(Color(hex: item.accentHex))
                    Text(hostLabel)
                        .font(.system(size: compact ? 8.5 : 10.5, weight: .medium, design: .monospaced))
                        .foregroundStyle(Color(hex: "#475569"))
                        .lineLimit(1)
                }
                Text(item.title)
                    .font(.system(size: compact ? 9.5 : 12.5, weight: .semibold))
                    .foregroundStyle(Color(hex: "#0F172A"))
                    .lineLimit(compact ? 2 : 3)
                if !compact && !item.note.isEmpty {
                    Text(item.note)
                        .font(.system(size: 11))
                        .foregroundStyle(Color(hex: "#64748B"))
                        .lineLimit(3)
                }
                Spacer(minLength: 0)
            }
            .padding(compact ? 6 : 14)
        }
    }

    private var hostLabel: String {
        guard let source = item.sourceURL,
              let url = URL(string: source),
              let host = url.host else {
            return "本地记录"
        }
        return host
    }
}
