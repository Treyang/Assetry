import AppKit
import AStudioCore
import SwiftUI
import UniformTypeIdentifiers

/// 三栏极简主窗口视图：左侧导航栏（`200 pt`，`#F7F7F7`）+ 中栏纯白瀑布流与搜索 + 右侧悬浮检查器。
struct MainWindowView: View {
    @Bindable var store: LibraryStore
    let onSwitchLibrary: () -> Void
    let onPasteClipboard: () -> Void
    let onImportFiles: () -> Void
    let onRevealLibraryInFinder: () -> Void
    let onToggleNotchPreview: () -> Void
    let onRelinkMissingFile: (UUID) -> Void

    @State private var isDropHighlighted: Bool = false
    @State private var isQuickNoteSheetPresented: Bool = false
    @State private var quickNoteDraft: String = ""

    var body: some View {
        ZStack {
            HStack(spacing: 0) {
                if !store.isSidebarCollapsed {
                    sidebarView
                    Rectangle()
                        .fill(DesignTokens.sidebarDivider)
                        .frame(width: 1)
                }

                // 中栏工作区（纯白 `#FFFFFF`）
                VStack(spacing: 0) {
                    toolbarView
                    Rectangle()
                        .fill(DesignTokens.sidebarDivider)
                        .frame(height: 1)

                    ZStack(alignment: .bottom) {
                        if store.isLibraryDisconnected {
                            disconnectedLibraryFallbackView
                        } else {
                            MasonryGridView(
                                store: store,
                                items: store.filteredItems,
                                onImportFiles: onImportFiles,
                                onOpenQuickLook: { itemID in
                                    store.quickLookItemID = itemID
                                }
                            )
                        }

                        if isDropHighlighted {
                            RoundedRectangle(cornerRadius: 14)
                                .strokeBorder(
                                    DesignTokens.selectionTeal,
                                    style: StrokeStyle(lineWidth: 2, dash: [8, 5])
                                )
                                .background(DesignTokens.selectionTeal.opacity(0.06), in: RoundedRectangle(cornerRadius: 14))
                                .overlay(
                                    Label("松开以收容到当前资产库", systemImage: "tray.and.arrow.down.fill")
                                        .font(.system(size: 14, weight: .semibold))
                                        .foregroundStyle(DesignTokens.selectionTeal)
                                        .padding(.horizontal, 16)
                                        .padding(.vertical, 10)
                                        .background(Color.white.opacity(0.95), in: Capsule())
                                )
                                .padding(14)
                                .allowsHitTesting(false)
                        }

                        if let toast = store.mainBannerToast {
                            bannerToastView(toast)
                                .padding(.bottom, 14)
                                .transition(.move(edge: .bottom).combined(with: .opacity))
                        }
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(DesignTokens.mainCanvasWhite)
                }
                .background(DesignTokens.mainCanvasWhite)
                .onDrop(of: [.fileURL, .url, .utf8PlainText], isTargeted: $isDropHighlighted) { providers in
                    handleDropProviders(providers)
                }

                // 右侧悬浮轻检查器
                if store.isInspectorVisible {
                    InspectorView(
                        store: store,
                        onOpenQuickLook: { itemID in
                            store.quickLookItemID = itemID
                        },
                        onRelinkMissingFile: onRelinkMissingFile
                    )
                    .background(DesignTokens.mainCanvasWhite)
                }
            }
            .background(DesignTokens.mainCanvasWhite)

            if let quickLookItem = store.quickLookItem {
                QuickLookOverlayView(store: store, item: quickLookItem)
            }
        }
        .preferredColorScheme(.light)
        .animation(.easeOut(duration: 0.16), value: store.isSidebarCollapsed)
        .animation(.easeOut(duration: 0.16), value: store.isInspectorVisible)
        .animation(.easeOut(duration: 0.18), value: store.mainBannerToast)
        .sheet(isPresented: $isQuickNoteSheetPresented) {
            quickNoteSheet
        }
    }

    // MARK: - 左侧边栏（200 pt，#F7F7F7）

    private var sidebarView: some View {
        VStack(alignment: .leading, spacing: 14) {
            // 顶部库切换器（36 pt 高）+ Finder 打开
            HStack(spacing: 6) {
                Button(action: onSwitchLibrary) {
                    HStack(spacing: 8) {
                        RoundedRectangle(cornerRadius: 7)
                            .fill(Color.black)
                            .frame(width: 24, height: 24)
                            .overlay(
                                Image(systemName: store.isDemoLibrary ? "sparkles" : "folder.fill")
                                    .font(.system(size: 11, weight: .semibold))
                                    .foregroundStyle(DesignTokens.notchSearchAccent)
                            )

                        VStack(alignment: .leading, spacing: 1) {
                            Text(store.libraryDisplayName)
                                .font(.system(size: 12.5, weight: .semibold))
                                .foregroundStyle(DesignTokens.primaryText)
                                .lineLimit(1)
                            Text(store.isDemoLibrary ? "示例体验库" : "本地文件夹")
                                .font(.system(size: 10))
                                .foregroundStyle(DesignTokens.subtleText)
                        }
                        Spacer(minLength: 0)
                        Image(systemName: "chevron.up.chevron.down")
                            .font(.system(size: 10))
                            .foregroundStyle(DesignTokens.subtleText)
                    }
                    .padding(.horizontal, 8)
                    .frame(height: 36)
                    .background(Color.white, in: RoundedRectangle(cornerRadius: 9))
                    .overlay(
                        RoundedRectangle(cornerRadius: 9)
                            .stroke(Color(hex: "#E6E6E6"), lineWidth: 1)
                    )
                }
                .buttonStyle(.plain)
                .help("切换或重选本地资产库文件夹")

                Button(action: onRevealLibraryInFinder) {
                    Image(systemName: "folder")
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(DesignTokens.primaryText)
                        .frame(width: 30, height: 36)
                        .background(Color.white, in: RoundedRectangle(cornerRadius: 9))
                        .overlay(
                            RoundedRectangle(cornerRadius: 9)
                                .stroke(Color(hex: "#E6E6E6"), lineWidth: 1)
                        )
                }
                .buttonStyle(.plain)
                .help("在 Finder 中打开当前资产库目录")
            }
            .padding(.top, 34)

            ScrollView(.vertical, showsIndicators: false) {
                VStack(alignment: .leading, spacing: 16) {
                    // 核心视图
                    VStack(alignment: .leading, spacing: 2) {
                        sidebarRow(
                            title: "全部素材",
                            icon: "square.grid.2x2",
                            count: store.totalCount,
                            filter: .all
                        )
                        sidebarRow(
                            title: "未打标",
                            icon: "tag.slash",
                            count: store.untaggedCount,
                            filter: .untagged
                        )
                    }

                    // 按类型
                    VStack(alignment: .leading, spacing: 4) {
                        sidebarSectionTitle("类型")
                        ForEach(AssetKind.allCases) { kind in
                            sidebarRow(
                                title: kind.displayName,
                                icon: kind.symbolName,
                                count: store.count(for: kind),
                                filter: .kind(kind)
                            )
                        }
                    }

                    // 标签列表
                    VStack(alignment: .leading, spacing: 4) {
                        sidebarSectionTitle("标签 (\(store.allTagsWithCounts.count))")
                        if store.allTagsWithCounts.isEmpty {
                            Text("暂无标签")
                                .font(.system(size: 11.5))
                                .foregroundStyle(DesignTokens.subtleText)
                                .padding(.horizontal, 8)
                                .padding(.vertical, 4)
                        } else {
                            ForEach(store.allTagsWithCounts, id: \.tag) { entry in
                                sidebarRow(
                                    title: entry.tag,
                                    icon: "number",
                                    count: entry.count,
                                    filter: .tag(entry.tag)
                                )
                            }
                        }
                    }
                }
            }

            Spacer(minLength: 4)

            // 原型期专设底部区域：刘海预览快捷开关 + 异常态演练选择器
            VStack(alignment: .leading, spacing: 8) {
                Divider()

                Button(action: onToggleNotchPreview) {
                    HStack(spacing: 6) {
                        Image(systemName: "rectangle.topthird.inset.filled")
                            .font(.system(size: 11.5))
                            .foregroundStyle(DesignTokens.selectionTeal)
                        Text(store.notchState == .collapsed ? "展开并钉住顶部刘海" : "收起顶部刘海")
                            .font(.system(size: 11.5, weight: .medium))
                            .foregroundStyle(DesignTokens.primaryText)
                        Spacer()
                    }
                    .padding(.horizontal, 8)
                    .padding(.vertical, 6)
                    .background(Color.white, in: RoundedRectangle(cornerRadius: 7))
                    .overlay(
                        RoundedRectangle(cornerRadius: 7)
                            .stroke(Color(hex: "#E5E7EB"), lineWidth: 1)
                    )
                }
                .buttonStyle(.plain)

                VStack(alignment: .leading, spacing: 4) {
                    HStack(spacing: 4) {
                        Image(systemName: "wrench.and.screwdriver")
                            .font(.system(size: 9.5))
                        Text("原型异常态演示")
                            .font(.system(size: 10.5, weight: .semibold))
                    }
                    .foregroundStyle(DesignTokens.subtleText)

                    Menu {
                        ForEach(PrototypeAnomalyMode.allCases) { mode in
                            Button {
                                store.applyAnomalyMode(mode)
                            } label: {
                                HStack {
                                    Text(mode.displayName)
                                    if store.anomalyMode == mode {
                                        Image(systemName: "checkmark")
                                    }
                                }
                            }
                        }
                    } label: {
                        HStack(spacing: 6) {
                            Circle()
                                .fill(store.anomalyMode == .none ? Color(hex: "#10B981") : Color(hex: "#F59E0B"))
                                .frame(width: 6, height: 6)
                            Text(store.anomalyMode.displayName)
                                .font(.system(size: 11.5, weight: .medium))
                                .foregroundStyle(DesignTokens.primaryText)
                            Spacer()
                            Image(systemName: "chevron.up.chevron.down")
                                .font(.system(size: 9.5))
                                .foregroundStyle(DesignTokens.subtleText)
                        }
                        .padding(.horizontal, 8)
                        .padding(.vertical, 6)
                        .frame(maxWidth: .infinity)
                        .contentShape(Rectangle())
                    }
                    .menuStyle(.borderlessButton)
                    .menuIndicator(.hidden)
                    .background(Color.white, in: RoundedRectangle(cornerRadius: 7))
                    .overlay(
                        RoundedRectangle(cornerRadius: 7)
                            .stroke(
                                store.anomalyMode == .none ? Color(hex: "#E5E7EB") : Color(hex: "#F59E0B"),
                                lineWidth: 1
                            )
                    )
                }
            }
            .padding(.bottom, 12)
        }
        .padding(.horizontal, 10)
        .frame(width: DesignTokens.sidebarWidth)
        .frame(maxHeight: .infinity)
        .background(DesignTokens.sidebarSurface)
    }

    private func sidebarSectionTitle(_ title: String) -> some View {
        Text(title)
            .font(.system(size: 10.5, weight: .semibold))
            .foregroundStyle(DesignTokens.subtleText)
            .padding(.horizontal, 8)
    }

    private func sidebarRow(title: String, icon: String, count: Int, filter: SidebarFilter) -> some View {
        let isSelected = store.sidebarFilter == filter
        return Button {
            store.sidebarFilter = filter
        } label: {
            HStack(spacing: 7) {
                Image(systemName: icon)
                    .font(.system(size: 11.5, weight: isSelected ? .semibold : .regular))
                    .foregroundStyle(isSelected ? DesignTokens.selectionTeal : DesignTokens.subtleText)
                    .frame(width: 15)
                Text(title)
                    .font(.system(size: 12.5, weight: isSelected ? .semibold : .regular))
                    .foregroundStyle(isSelected ? DesignTokens.primaryText : Color(hex: "#374151"))
                    .lineLimit(1)
                Spacer(minLength: 4)
                Text("\(count)")
                    .font(.system(size: 10.5, design: .monospaced))
                    .foregroundStyle(isSelected ? DesignTokens.selectionTeal : Color(hex: "#9CA3AF"))
            }
            .padding(.horizontal, 8)
            .frame(height: 27)
            .background(
                isSelected ? DesignTokens.selectionTeal.opacity(0.11) : Color.clear,
                in: RoundedRectangle(cornerRadius: 7)
            )
        }
        .buttonStyle(.plain)
    }

    // MARK: - 顶部工具栏（52 pt）

    private var toolbarView: some View {
        HStack(spacing: 10) {
            Button {
                store.isSidebarCollapsed.toggle()
            } label: {
                Image(systemName: "sidebar.left")
                    .font(.system(size: 13))
                    .foregroundStyle(DesignTokens.primaryText)
                    .frame(width: 28, height: 28)
                    .background(Color(hex: "#F5F5F5"), in: RoundedRectangle(cornerRadius: 7))
            }
            .buttonStyle(.plain)
            .help("折叠 / 展开左侧边栏")

            VStack(alignment: .leading, spacing: 1) {
                Text(currentViewTitle)
                    .font(.system(size: 14, weight: .semibold))
                    .foregroundStyle(DesignTokens.primaryText)
                Text("\(store.filteredItems.count) 项素材")
                    .font(.system(size: 10.5))
                    .foregroundStyle(DesignTokens.subtleText)
            }

            Spacer(minLength: 8)

            // 实时中文搜索框（覆盖标题、备注、标签、来源 URL 及模拟 OCR 正文）
            HStack(spacing: 6) {
                Image(systemName: "magnifyingglass")
                    .font(.system(size: 11.5))
                    .foregroundStyle(DesignTokens.subtleText)
                TextField("搜索标题、Prompt、标签或图中 OCR 文字…", text: $store.searchQuery)
                    .textFieldStyle(.plain)
                    .font(.system(size: 12.5))
                    .foregroundStyle(DesignTokens.primaryText)
                if !store.searchQuery.isEmpty {
                    Button {
                        store.searchQuery = ""
                    } label: {
                        Image(systemName: "xmark.circle.fill")
                            .font(.system(size: 12))
                            .foregroundStyle(Color(hex: "#9CA3AF"))
                    }
                    .buttonStyle(.plain)
                }
            }
            .padding(.horizontal, 10)
            .frame(width: 290, height: 30)
            .background(Color(hex: "#F5F5F5"), in: RoundedRectangle(cornerRadius: 8))
            .overlay(
                RoundedRectangle(cornerRadius: 8)
                    .stroke(
                        store.searchQuery.isEmpty ? Color(hex: "#E5E7EB") : DesignTokens.selectionTeal,
                        lineWidth: 1
                    )
            )

            // 快捷收容按钮组
            HStack(spacing: 6) {
                toolbarIconButton(systemName: "doc.on.clipboard", help: "粘贴剪贴板入库 (⌘V)", action: onPasteClipboard)
                toolbarIconButton(systemName: "square.and.pencil", help: "新建文字 / 链接卡片") {
                    quickNoteDraft = ""
                    isQuickNoteSheetPresented = true
                }
                toolbarIconButton(systemName: "plus", help: "选择本地文件导入", action: onImportFiles)
                toolbarIconButton(
                    systemName: "sidebar.right",
                    help: "显示 / 隐藏右侧检查器 (I)",
                    isActive: store.isInspectorVisible
                ) {
                    store.isInspectorVisible.toggle()
                }
            }
        }
        .padding(.horizontal, 16)
        .frame(height: DesignTokens.toolbarHeight)
        .background(DesignTokens.mainCanvasWhite)
    }

    private func toolbarIconButton(
        systemName: String,
        help: String,
        isActive: Bool = false,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            Image(systemName: systemName)
                .font(.system(size: 12.5, weight: .medium))
                .foregroundStyle(isActive ? DesignTokens.selectionTeal : DesignTokens.primaryText)
                .frame(width: 28, height: 28)
                .background(
                    isActive ? DesignTokens.selectionTeal.opacity(0.12) : Color(hex: "#F5F5F5"),
                    in: RoundedRectangle(cornerRadius: 7)
                )
        }
        .buttonStyle(.plain)
        .help(help)
    }

    private var currentViewTitle: String {
        switch store.sidebarFilter {
        case .all: return "全部灵感"
        case .untagged: return "未打标"
        case let .kind(kind): return kind.displayName
        case let .tag(tag): return "#\(tag)"
        }
    }

    // MARK: - 异常兜底与提示条

    private var disconnectedLibraryFallbackView: some View {
        VStack(spacing: 14) {
            Image(systemName: "externaldrive.badge.xmark")
                .font(.system(size: 40, weight: .light))
                .foregroundStyle(Color(hex: "#D97706"))
            Text("当前资产库路径已失联")
                .font(.system(size: 17, weight: .bold))
                .foregroundStyle(DesignTokens.primaryText)
            Text("找不到「\(store.disconnectedPathText ?? "")」。这通常发生在移动硬盘已拔出或文件夹被改名时。为保护原有数据，astudio 绝不会静默另建空库或覆写原目录。")
                .font(.system(size: 13))
                .foregroundStyle(DesignTokens.subtleText)
                .multilineTextAlignment(.center)
                .frame(maxWidth: 440)

            HStack(spacing: 10) {
                Button {
                    onSwitchLibrary()
                } label: {
                    Label("重新定位 / 切换其他库", systemImage: "folder.badge.questionmark")
                }
                .buttonStyle(.borderedProminent)
                .tint(DesignTokens.selectionTeal)

                if store.anomalyMode == .disconnectedLibrary {
                    Button("退出失联演示并恢复") {
                        store.applyAnomalyMode(.none)
                    }
                    .buttonStyle(.bordered)
                }
            }
            .padding(.top, 4)
        }
        .padding(32)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private func bannerToastView(_ message: String) -> some View {
        HStack(spacing: 10) {
            Text(message)
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(.white)
            if store.lastDeletedItem != nil {
                Button("撤回") {
                    _ = store.undoLastDelete()
                }
                .buttonStyle(.plain)
                .font(.system(size: 12, weight: .bold))
                .foregroundStyle(DesignTokens.notchSearchAccent)
            }
            Button {
                store.mainBannerToast = nil
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 10, weight: .semibold))
                    .foregroundStyle(.white.opacity(0.65))
            }
            .buttonStyle(.plain)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 8)
        .background(Color.black.opacity(0.86), in: Capsule())
        .shadow(color: .black.opacity(0.18), radius: 10, y: 4)
    }

    private var quickNoteSheet: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("记一条文字 / Prompt / 网页链接")
                .font(.system(size: 15, weight: .semibold))
                .foregroundStyle(DesignTokens.primaryText)
            Text("输入纯 http/https 网址会自动识别为网页链接卡片，其他内容会保存为文本 / Prompt 卡片。")
                .font(.system(size: 12))
                .foregroundStyle(DesignTokens.subtleText)

            TextEditor(text: $quickNoteDraft)
                .font(.system(size: 13))
                .frame(height: 140)
                .padding(6)
                .overlay(
                    RoundedRectangle(cornerRadius: 8)
                        .stroke(Color(hex: "#D1D5DB"), lineWidth: 1)
                )

            HStack {
                Spacer()
                Button("取消") {
                    isQuickNoteSheetPresented = false
                }
                .buttonStyle(.bordered)

                Button("收容进库") {
                    if store.ingestTextOrURL(quickNoteDraft, fromNotch: false) != nil {
                        isQuickNoteSheetPresented = false
                    }
                }
                .buttonStyle(.borderedProminent)
                .tint(DesignTokens.selectionTeal)
                .disabled(quickNoteDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
        }
        .padding(20)
        .frame(width: 440)
    }

    // MARK: - 主窗口拖放接入

    private func handleDropProviders(_ providers: [NSItemProvider]) -> Bool {
        var accepted = false
        for provider in providers {
            if provider.hasItemConformingToTypeIdentifier(UTType.fileURL.identifier) {
                accepted = true
                provider.loadItem(forTypeIdentifier: UTType.fileURL.identifier, options: nil) { item, _ in
                    let resolvedURL: URL?
                    if let data = item as? Data {
                        resolvedURL = URL(dataRepresentation: data, relativeTo: nil)
                    } else if let url = item as? URL {
                        resolvedURL = url
                    } else {
                        resolvedURL = nil
                    }
                    guard let resolvedURL else { return }
                    Task { @MainActor in
                        store.ingestFiles([resolvedURL], fromNotch: false)
                    }
                }
            } else if provider.hasItemConformingToTypeIdentifier(UTType.url.identifier) {
                accepted = true
                provider.loadItem(forTypeIdentifier: UTType.url.identifier, options: nil) { item, _ in
                    let text: String?
                    if let data = item as? Data, let url = URL(dataRepresentation: data, relativeTo: nil) {
                        text = url.absoluteString
                    } else if let url = item as? URL {
                        text = url.absoluteString
                    } else {
                        text = nil
                    }
                    guard let text else { return }
                    Task { @MainActor in
                        store.ingestTextOrURL(text, fromNotch: false)
                    }
                }
            } else if provider.hasItemConformingToTypeIdentifier(UTType.utf8PlainText.identifier) {
                accepted = true
                provider.loadItem(forTypeIdentifier: UTType.utf8PlainText.identifier, options: nil) { item, _ in
                    let text: String?
                    if let str = item as? String {
                        text = str
                    } else if let data = item as? Data {
                        text = String(data: data, encoding: .utf8)
                    } else {
                        text = nil
                    }
                    guard let text else { return }
                    Task { @MainActor in
                        store.ingestTextOrURL(text, fromNotch: false)
                    }
                }
            }
        }
        return accepted
    }
}
