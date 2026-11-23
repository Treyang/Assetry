import AppKit
import AStudioCore
import SwiftUI

/// 多列高度自适应瀑布流画布：根据画布宽度自动决定列数，按最短列贪心排布，支持选卡、双击大图、拖拽出图与空态引导。
struct MasonryGridView: View {
    @Bindable var store: LibraryStore
    let items: [AssetItem]
    let onImportFiles: () -> Void
    let onOpenQuickLook: (UUID) -> Void

    @State private var hoveredItemID: UUID?
    @State private var copiedItemID: UUID?

    private let horizontalPadding: CGFloat = 18
    private let columnSpacing: CGFloat = 14
    private let rowSpacing: CGFloat = 14

    var body: some View {
        GeometryReader { geometry in
            let availableWidth = max(260, geometry.size.width - horizontalPadding * 2)
            let columnCount = Self.resolveColumnCount(for: availableWidth)
            let columnWidth = (availableWidth - CGFloat(columnCount - 1) * columnSpacing) / CGFloat(columnCount)

            if items.isEmpty {
                emptyStateView
                    .frame(width: geometry.size.width, height: geometry.size.height)
            } else {
                let columns = Self.distribute(items: items, columnCount: columnCount, columnWidth: columnWidth)
                ScrollView(.vertical, showsIndicators: true) {
                    HStack(alignment: .top, spacing: columnSpacing) {
                        ForEach(0..<columnCount, id: \.self) { colIndex in
                            LazyVStack(spacing: rowSpacing) {
                                ForEach(columns[colIndex]) { item in
                                    assetCard(item, cardWidth: columnWidth)
                                }
                            }
                            .frame(width: columnWidth)
                        }
                    }
                    .padding(.horizontal, horizontalPadding)
                    .padding(.vertical, 16)
                }
            }
        }
    }

    private func assetCard(_ item: AssetItem, cardWidth: CGFloat) -> some View {
        let isSelected = store.selectedItemID == item.id
        let isHovered = hoveredItemID == item.id
        let clampedAspect = min(max(item.aspectRatio, 0.62), 1.85)
        let previewHeight = max(118, min(320, cardWidth / clampedAspect))

        return VStack(alignment: .leading, spacing: 0) {
            ZStack(alignment: .topLeading) {
                AssetThumbnailView(item: item, compact: false)
                    .frame(width: cardWidth, height: previewHeight)

                // 仅在鼠标悬停时于左上角轻浮现类型徽标，常态保持画布画面 100% 干净无遮挡
                if isHovered {
                    HStack(spacing: 4) {
                        Image(systemName: item.kind.symbolName)
                            .font(.system(size: 9.5, weight: .semibold))
                        Text(item.kind.shortLabel)
                            .font(.system(size: 9.5, weight: .semibold))
                    }
                    .foregroundStyle(.white)
                    .padding(.horizontal, 7)
                    .padding(.vertical, 3.5)
                    .background(Color.black.opacity(0.62), in: Capsule())
                    .padding(8)
                    .transition(.opacity)
                }

                // 悬停时浮现的快捷预览 / 复制悬浮操作
                if isHovered {
                    VStack {
                        Spacer()
                        HStack(spacing: 6) {
                            Spacer()
                            Button {
                                copyPrimaryContent(of: item)
                            } label: {
                                Label(
                                    copiedItemID == item.id ? "已复制" : "复制",
                                    systemImage: copiedItemID == item.id ? "checkmark" : "doc.on.doc"
                                )
                                .font(.system(size: 10.5, weight: .medium))
                                .foregroundStyle(.white)
                                .padding(.horizontal, 8)
                                .padding(.vertical, 4)
                                .background(
                                    copiedItemID == item.id ? DesignTokens.selectionTeal : Color.black.opacity(0.72),
                                    in: Capsule()
                                )
                            }
                            .buttonStyle(.plain)

                            Button {
                                store.selectedItemID = item.id
                                onOpenQuickLook(item.id)
                            } label: {
                                Image(systemName: "eye")
                                    .font(.system(size: 11, weight: .semibold))
                                    .foregroundStyle(.white)
                                    .frame(width: 24, height: 24)
                                    .background(Color.black.opacity(0.72), in: Circle())
                            }
                            .buttonStyle(.plain)
                            .help("Quick Look 预览 (Space)")
                        }
                        .padding(8)
                    }
                    .transition(.opacity)
                }
            }
            .frame(width: cardWidth, height: previewHeight)
            .clipped()

            // 卡片底部极简信息条：标题 + 最多 2 枚标签
            VStack(alignment: .leading, spacing: 5) {
                Text(item.title)
                    .font(.system(size: 12.5, weight: .medium))
                    .foregroundStyle(DesignTokens.primaryText)
                    .lineLimit(1)

                HStack(spacing: 5) {
                    HStack(spacing: 5) {
                        if item.tags.isEmpty {
                            Text("未打标")
                                .font(.system(size: 10))
                                .lineLimit(1)
                                .foregroundStyle(Color(hex: "#9CA3AF"))
                        } else {
                            ForEach(item.tags.prefix(2), id: \.self) { tag in
                                Text("#\(tag)")
                                    .font(.system(size: 10, weight: .medium))
                                    .lineLimit(1)
                                    .fixedSize(horizontal: true, vertical: false)
                                    .foregroundStyle(DesignTokens.selectionTeal)
                                    .padding(.horizontal, 6)
                                    .padding(.vertical, 2)
                                    .background(DesignTokens.selectionTeal.opacity(0.10), in: Capsule())
                            }
                            if item.tags.count > 2 {
                                Text("+\(item.tags.count - 2)")
                                    .font(.system(size: 10))
                                    .lineLimit(1)
                                    .fixedSize(horizontal: true, vertical: false)
                                    .foregroundStyle(DesignTokens.subtleText)
                            }
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .clipped()

                    if item.ocrStatus.extractedText != nil {
                        Text("OCR")
                            .font(.system(size: 9, weight: .bold, design: .monospaced))
                            .lineLimit(1)
                            .fixedSize(horizontal: true, vertical: false)
                            .foregroundStyle(DesignTokens.subtleText)
                            .padding(.horizontal, 4)
                            .padding(.vertical, 1.5)
                            .background(Color(hex: "#F3F4F6"), in: RoundedRectangle(cornerRadius: 4))
                    }
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 9)
            .background(Color.white)
        }
        .background(Color.white)
        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .stroke(
                    isSelected ? DesignTokens.selectionTeal : Color(hex: "#EAEAEA"),
                    lineWidth: isSelected ? 2 : 1
                )
        )
        .shadow(
            color: Color.black.opacity(isSelected ? 0.08 : (isHovered ? 0.06 : 0.03)),
            radius: isSelected ? 8 : 5,
            y: 2
        )
        .contentShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
        .onHover { hovering in
            withAnimation(.easeOut(duration: 0.14)) {
                hoveredItemID = hovering ? item.id : (hoveredItemID == item.id ? nil : hoveredItemID)
            }
        }
        .onTapGesture(count: 2) {
            store.selectedItemID = item.id
            onOpenQuickLook(item.id)
        }
        .onTapGesture(count: 1) {
            store.selectedItemID = item.id
        }
        .onDrag {
            PasteboardHelper.makeItemProvider(for: item)
        }
    }

    private var emptyStateView: some View {
        let isFilteredEmpty = store.totalCount > 0 && (!store.searchQuery.isEmpty || store.sidebarFilter != .all)

        return VStack(spacing: 14) {
            Image(systemName: isFilteredEmpty ? "magnifyingglass" : "photo.stack")
                .font(.system(size: 36, weight: .light))
                .foregroundStyle(Color(hex: "#9CA3AF"))

            if isFilteredEmpty {
                Text(store.searchQuery.isEmpty ? "当前分类下还没有素材" : "没有找到匹配「\(store.searchQuery)」的内容")
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(DesignTokens.primaryText)
                Text("搜索支持同时匹配标题、备注、标签、来源网址与图片 OCR 文字。")
                    .font(.system(size: 12.5))
                    .foregroundStyle(DesignTokens.subtleText)
                Button("清空搜索与筛选") {
                    store.searchQuery = ""
                    store.sidebarFilter = .all
                }
                .buttonStyle(.bordered)
            } else {
                Text("资产库还是空的")
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(DesignTokens.primaryText)
                Text("把任意截图、图片或文本拖进这里（或屏幕顶部刘海药丸），也可以按 ⌘V 直接粘贴剪贴板。")
                    .font(.system(size: 12.5))
                    .foregroundStyle(DesignTokens.subtleText)
                    .multilineTextAlignment(.center)
                    .frame(maxWidth: 380)

                HStack(spacing: 10) {
                    Button {
                        onImportFiles()
                    } label: {
                        Label("选择文件导入", systemImage: "tray.and.arrow.down")
                    }
                    .buttonStyle(.borderedProminent)
                    .tint(DesignTokens.selectionTeal)

                    Button("载入 10 条示例素材先体验") {
                        store.loadSampleItemsIntoCurrentLibrary()
                    }
                    .buttonStyle(.bordered)
                }
                .padding(.top, 4)
            }
        }
        .padding(32)
    }

    private func copyPrimaryContent(of item: AssetItem) {
        let pb = NSPasteboard.general
        pb.clearContents()
        if let localURL = item.localFileURL, let image = NSImage(contentsOf: localURL) {
            pb.writeObjects([image])
        } else if item.kind == .link, let urlStr = item.sourceURL {
            pb.setString(urlStr, forType: .string)
        } else {
            let text = item.note.isEmpty ? (item.ocrStatus.extractedText ?? item.title) : item.note
            pb.setString(text, forType: .string)
        }
        copiedItemID = item.id
        store.mainBannerToast = "已复制「\(item.title)」到剪贴板"
        DispatchQueue.main.asyncAfter(deadline: .now() + 1.4) {
            if copiedItemID == item.id {
                copiedItemID = nil
            }
        }
    }

    private static func resolveColumnCount(for width: CGFloat) -> Int {
        switch width {
        case ..<460: return 2
        case 460..<760: return 3
        default: return 4
        }
    }

    /// 贪心把每张卡片分配到当前估算累计高度最短的列，保持瀑布流底端平衡。
    private static func distribute(items: [AssetItem], columnCount: Int, columnWidth: CGFloat) -> [[AssetItem]] {
        var columns = Array(repeating: [AssetItem](), count: columnCount)
        var heights = Array(repeating: CGFloat(0), count: columnCount)

        for item in items {
            let targetIndex = heights.indices.min(by: { heights[$0] < heights[$1] }) ?? 0
            columns[targetIndex].append(item)
            let clampedAspect = min(max(item.aspectRatio, 0.62), 1.85)
            let estimatedHeight = max(118, min(320, columnWidth / clampedAspect)) + 56
            heights[targetIndex] += estimatedHeight
        }
        return columns
    }
}
