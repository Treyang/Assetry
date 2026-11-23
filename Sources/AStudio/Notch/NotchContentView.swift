import AppKit
import AStudioCore
import SwiftUI

/// 屏幕顶部刘海悬浮操作盘的全部交互形态：收起药丸 / 标准展开盘 / 拖入虚线目标 / 紧致整理小条。
struct NotchContentView: View {
    @Bindable var store: LibraryStore
    let hasPhysicalNotch: Bool
    let onPasteClipboard: () -> Void
    let onImportFiles: () -> Void
    let onOpenMainWindow: () -> Void
    let onSwitchLibrary: () -> Void
    let onSelectItemAndOpenMain: (UUID) -> Void
    let onFocusRequirementChanged: (Bool) -> Void

    @State private var quickTextDraft: String = ""
    @State private var organizeTagDraft: String = ""
    @State private var organizeNoteDraft: String = ""
    @State private var activeOrganizeEditor: OrganizeInlineEditor = .none

    private enum OrganizeInlineEditor: Equatable {
        case none
        case tag
        case note
    }

    private var needsKeyboardFocus: Bool {
        switch store.notchState {
        case .expanded:
            return store.isNotchSearchExpanded || store.isNotchQuickTextComposerOpen
        case .organizeToast:
            return activeOrganizeEditor != .none
        case .collapsed, .dropTarget:
            return false
        }
    }

    var body: some View {
        ZStack(alignment: .top) {
            Color.clear

            switch store.notchState {
            case .collapsed:
                collapsedPillView
                    .transition(.opacity.combined(with: .scale(scale: 0.92, anchor: .top)))

            case .expanded:
                expandedPanelView
                    .transition(.opacity.combined(with: .scale(scale: 0.96, anchor: .top)))

            case .dropTarget:
                dropTargetPanelView
                    .transition(.opacity.combined(with: .scale(scale: 0.96, anchor: .top)))

            case let .organizeToast(itemID):
                organizeToastView(itemID: itemID)
                    .transition(.opacity.combined(with: .scale(scale: 0.95, anchor: .top)))
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
        .animation(.spring(response: 0.24, dampingFraction: 0.86), value: store.notchState)
        .animation(.easeOut(duration: 0.16), value: store.isNotchSearchExpanded)
        .animation(.easeOut(duration: 0.16), value: store.isNotchQuickTextComposerOpen)
        .onChange(of: needsKeyboardFocus) { _, newValue in
            onFocusRequirementChanged(newValue)
        }
        .onChange(of: store.notchState) { _, newState in
            if case .organizeToast = newState {
                activeOrganizeEditor = .none
                organizeTagDraft = ""
                if let item = store.activeOrganizeItem {
                    organizeNoteDraft = item.note
                }
            } else {
                activeOrganizeEditor = .none
            }
            onFocusRequirementChanged(needsKeyboardFocus)
        }
    }

    // MARK: - 1. 收起态顶部药丸（无物理刘海屏显示 60×5 pt 灰黑药丸）

    private var collapsedPillView: some View {
        ZStack(alignment: .top) {
            // 透明触控热区，点击亦可立即展开
            Color.clear
                .frame(width: DesignTokens.notchCollapsedHotzoneSize.width, height: DesignTokens.notchCollapsedHotzoneSize.height)
                .contentShape(Rectangle())
                .onTapGesture {
                    store.expandNotch()
                }

            if !hasPhysicalNotch {
                Capsule(style: .continuous)
                    .fill(DesignTokens.pillColor)
                    .frame(width: DesignTokens.pillWidth, height: DesignTokens.pillHeight)
                    .overlay(
                        Capsule(style: .continuous)
                            .stroke(Color.white.opacity(0.14), lineWidth: 0.5)
                    )
                    .padding(.top, 1)
            } else {
                // 有物理刘海屏：紧贴系统刘海边缘给出极克制的微光青绿指示点（仅失联/提示态显示）
                if store.isLibraryDisconnected {
                    Capsule(style: .continuous)
                        .fill(Color(hex: "#F59E0B"))
                        .frame(width: 28, height: 3)
                        .padding(.top, 2)
                }
            }
        }
    }

    // MARK: - 2. 展开态操作盘（680 × 252 pt 纯黑，顶部耳翼 692 pt，底圆角 26 pt）

    private var expandedPanelView: some View {
        let ear = DesignTokens.notchEarRadius
        let totalWidth = DesignTokens.notchExpandedWidth + ear * 2

        return VStack(spacing: 10) {
            // 第 1 行：顶栏（左库名，右钉住 / 打开主窗 / 切换库）
            HStack(spacing: 8) {
                HStack(spacing: 6) {
                    Circle()
                        .fill(store.isLibraryDisconnected ? Color(hex: "#F59E0B") : DesignTokens.notchSearchAccent)
                        .frame(width: 7, height: 7)
                    Text("astudio")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(.white)
                    Text("·")
                        .foregroundStyle(.white.opacity(0.4))
                    Text(store.libraryDisplayName)
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(.white.opacity(0.75))
                        .lineLimit(1)
                    if store.isLibraryDisconnected {
                        Text("路径失联")
                            .font(.system(size: 10, weight: .semibold))
                            .foregroundStyle(Color(hex: "#FDE68A"))
                            .padding(.horizontal, 6)
                            .padding(.vertical, 2)
                            .background(Color(hex: "#92400E").opacity(0.65), in: Capsule())
                    }
                }

                Spacer()

                if let hint = store.notchStatusHint {
                    Text(hint)
                        .font(.system(size: 10.5))
                        .foregroundStyle(Color(hex: "#A7F3D0"))
                        .lineLimit(1)
                        .truncationMode(.tail)
                        .frame(maxWidth: 260, alignment: .trailing)
                }

                HStack(spacing: 6) {
                    notchTopIconButton(
                        systemName: store.isNotchPinned ? "pin.fill" : "pin",
                        help: store.isNotchPinned ? "取消钉住（移出鼠标自动收起）" : "钉住刘海面板",
                        isActive: store.isNotchPinned
                    ) {
                        store.toggleNotchPin()
                    }

                    notchTopIconButton(
                        systemName: "macwindow",
                        help: "打开 astudio 主窗口",
                        isActive: false
                    ) {
                        onOpenMainWindow()
                    }

                    notchTopIconButton(
                        systemName: "folder.badge.gearshape",
                        help: "切换或管理资产库目录",
                        isActive: false
                    ) {
                        onSwitchLibrary()
                    }
                }
            }
            .padding(.top, 10)

            // 第 2 行：已拍板 1A 精简 3 键（粘贴剪贴板 / 记一条文字或链接 / 选文件导入）
            if store.isNotchQuickTextComposerOpen {
                quickTextComposerRow
            } else {
                HStack(spacing: 8) {
                    notchQuickActionCard(
                        icon: "doc.on.clipboard",
                        title: "粘贴剪贴板",
                        shortcut: "⌘V",
                        subtitle: "截图 / 文字 / 链接一键收入"
                    ) {
                        onPasteClipboard()
                    }

                    notchQuickActionCard(
                        icon: "square.and.pencil",
                        title: "记一条文字 / 链接",
                        shortcut: "文字",
                        subtitle: "随手记 Prompt、灵感或网址"
                    ) {
                        quickTextDraft = ""
                        store.isNotchSearchExpanded = false
                        store.isNotchQuickTextComposerOpen = true
                    }

                    notchQuickActionCard(
                        icon: "tray.and.arrow.down",
                        title: "选文件导入",
                        shortcut: "导入",
                        subtitle: "或直接把任意文件拖进顶部刘海"
                    ) {
                        onImportFiles()
                    }
                }
                .frame(height: 68)
            }

            // 第 3 行：筛选与原地青绿搜索框（保持面板总高 252 pt 不变）
            HStack(spacing: 8) {
                notchFilterPill(title: "最近收集", isSelected: !store.notchFilterUntaggedOnly) {
                    store.notchFilterUntaggedOnly = false
                }
                notchFilterPill(title: "未打标 (\(store.untaggedCount))", isSelected: store.notchFilterUntaggedOnly) {
                    store.notchFilterUntaggedOnly = true
                }

                if store.isNotchSearchExpanded {
                    HStack(spacing: 6) {
                        Image(systemName: "magnifyingglass")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(DesignTokens.notchSearchAccent)
                        TextField("搜索标题、备注、标签或图中文字…", text: $store.notchSearchQuery)
                            .textFieldStyle(.plain)
                            .font(.system(size: 11.5))
                            .foregroundStyle(.white)
                        if !store.notchSearchQuery.isEmpty {
                            Button {
                                store.notchSearchQuery = ""
                            } label: {
                                Image(systemName: "xmark.circle.fill")
                                    .font(.system(size: 11))
                                    .foregroundStyle(.white.opacity(0.5))
                            }
                            .buttonStyle(.plain)
                        }
                        Button {
                            store.notchSearchQuery = ""
                            store.isNotchSearchExpanded = false
                        } label: {
                            Text("收起")
                                .font(.system(size: 10.5))
                                .foregroundStyle(.white.opacity(0.65))
                        }
                        .buttonStyle(.plain)
                    }
                    .padding(.horizontal, 9)
                    .frame(width: 248, height: 24)
                    .background(Color(hex: "#101818"), in: RoundedRectangle(cornerRadius: 7))
                    .overlay(
                        RoundedRectangle(cornerRadius: 7)
                            .stroke(DesignTokens.notchSearchAccent, lineWidth: 1.2)
                    )
                } else {
                    Button {
                        store.isNotchQuickTextComposerOpen = false
                        store.isNotchSearchExpanded = true
                    } label: {
                        HStack(spacing: 4) {
                            Image(systemName: "magnifyingglass")
                                .font(.system(size: 10.5))
                            Text("搜索")
                                .font(.system(size: 11))
                        }
                        .foregroundStyle(.white.opacity(0.75))
                        .padding(.horizontal, 9)
                        .frame(height: 22)
                        .background(Color.white.opacity(0.08), in: Capsule())
                    }
                    .buttonStyle(.plain)
                }

                Spacer()

                Button {
                    onOpenMainWindow()
                } label: {
                    HStack(spacing: 3) {
                        Text("全部 \(store.totalCount)")
                            .font(.system(size: 11))
                        Image(systemName: "chevron.right")
                            .font(.system(size: 9.5, weight: .semibold))
                    }
                    .foregroundStyle(.white.opacity(0.68))
                }
                .buttonStyle(.plain)
            }

            // 第 4 行：最近卡片横排货架（支持直接向外拖出到其他 App，也支持点击定位主窗）
            recentShelfStrip
                .frame(height: 92)
        }
        .padding(.horizontal, 18 + ear)
        .padding(.bottom, 14)
        .frame(width: totalWidth, height: DesignTokens.notchExpandedHeight, alignment: .top)
        .background(
            NotchShape(
                topEarRadius: ear,
                bottomCornerRadius: DesignTokens.notchBottomRadius
            )
            .fill(DesignTokens.notchBackground)
            .shadow(color: Color.black.opacity(0.36), radius: 14, y: 8)
        )
        .preferredColorScheme(.dark)
    }

    private var quickTextComposerRow: some View {
        HStack(spacing: 8) {
            VStack(alignment: .leading, spacing: 4) {
                Text("快速记一条灵感 / Prompt / 网页链接")
                    .font(.system(size: 10.5, weight: .medium))
                    .foregroundStyle(DesignTokens.notchSearchAccent)
                TextField("粘贴链接或输入文字，回车即收容…", text: $quickTextDraft)
                    .textFieldStyle(.plain)
                    .font(.system(size: 12.5))
                    .foregroundStyle(.white)
                    .onSubmit {
                        submitQuickText()
                    }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 9)
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
            .background(DesignTokens.notchCardFill, in: RoundedRectangle(cornerRadius: 11))
            .overlay(
                RoundedRectangle(cornerRadius: 11)
                    .stroke(DesignTokens.notchSearchAccent.opacity(0.75), lineWidth: 1.2)
            )

            VStack(spacing: 6) {
                Button("收容") {
                    submitQuickText()
                }
                .buttonStyle(.borderedProminent)
                .tint(DesignTokens.notchSearchAccent)
                .controlSize(.small)

                Button("取消") {
                    quickTextDraft = ""
                    store.isNotchQuickTextComposerOpen = false
                }
                .buttonStyle(.plain)
                .font(.system(size: 11))
                .foregroundStyle(.white.opacity(0.65))
            }
            .frame(width: 62)
        }
        .frame(height: 68)
    }

    private func submitQuickText() {
        if store.ingestTextOrURL(quickTextDraft, fromNotch: true) != nil {
            quickTextDraft = ""
        }
    }

    private var recentShelfStrip: some View {
        Group {
            if store.isLibraryDisconnected {
                HStack(spacing: 10) {
                    Image(systemName: "externaldrive.badge.xmark")
                        .font(.system(size: 18))
                        .foregroundStyle(Color(hex: "#F59E0B"))
                    VStack(alignment: .leading, spacing: 2) {
                        Text("资产库目录已失联：\(store.disconnectedPathText ?? "")")
                            .font(.system(size: 11.5, weight: .semibold))
                            .foregroundStyle(.white)
                            .lineLimit(1)
                        Text("请接回硬盘后重新定位，或切到其他本地库；绝不会覆盖原数据")
                            .font(.system(size: 10.5))
                            .foregroundStyle(.white.opacity(0.65))
                    }
                    Spacer()
                    Button("重新定位") {
                        onSwitchLibrary()
                    }
                    .buttonStyle(.borderedProminent)
                    .tint(Color(hex: "#D97706"))
                    .controlSize(.small)
                }
                .padding(.horizontal, 12)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(DesignTokens.notchCardFill, in: RoundedRectangle(cornerRadius: 12))
            } else if store.notchFilteredItems.isEmpty {
                HStack(spacing: 8) {
                    Image(systemName: store.notchSearchQuery.isEmpty ? "tray" : "magnifyingglass")
                        .font(.system(size: 14))
                        .foregroundStyle(.white.opacity(0.45))
                    Text(store.notchSearchQuery.isEmpty ? "这里还没有素材，拖张截图进来或点上方「粘贴剪贴板」试试" : "没有找到匹配「\(store.notchSearchQuery)」的素材")
                        .font(.system(size: 11.5))
                        .foregroundStyle(.white.opacity(0.6))
                    Spacer()
                    if !store.notchSearchQuery.isEmpty {
                        Button("清空搜索") {
                            store.notchSearchQuery = ""
                        }
                        .buttonStyle(.plain)
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(DesignTokens.notchSearchAccent)
                    }
                }
                .padding(.horizontal, 12)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(DesignTokens.notchCardFill, in: RoundedRectangle(cornerRadius: 12))
            } else {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 8) {
                        ForEach(store.notchFilteredItems.prefix(12)) { item in
                            notchMiniCard(item)
                        }
                    }
                }
            }
        }
    }

    private func notchMiniCard(_ item: AssetItem) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            AssetThumbnailView(item: item, compact: true)
                .frame(width: 112, height: 64)
                .clipShape(RoundedRectangle(cornerRadius: 8))
                .overlay(
                    RoundedRectangle(cornerRadius: 8)
                        .stroke(
                            store.selectedItemID == item.id
                                ? DesignTokens.notchSearchAccent
                                : Color.white.opacity(0.1),
                            lineWidth: store.selectedItemID == item.id ? 1.5 : 0.7
                        )
                )

            HStack(spacing: 4) {
                Image(systemName: item.kind.symbolName)
                    .font(.system(size: 9))
                    .foregroundStyle(.white.opacity(0.5))
                Text(item.title)
                    .font(.system(size: 10.5, weight: .medium))
                    .foregroundStyle(.white.opacity(0.88))
                    .lineLimit(1)
            }
            .frame(width: 112, alignment: .leading)
        }
        .padding(4)
        .background(DesignTokens.notchCardFill, in: RoundedRectangle(cornerRadius: 10))
        .contentShape(Rectangle())
        .onTapGesture {
            onSelectItemAndOpenMain(item.id)
        }
        .onDrag {
            PasteboardHelper.makeItemProvider(for: item)
        }
        .help("点击在主窗口查看，或直接拖出到其他应用复用")
    }

    private func notchQuickActionCard(
        icon: String,
        title: String,
        shortcut: String,
        subtitle: String,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            VStack(alignment: .leading, spacing: 5) {
                HStack {
                    Image(systemName: icon)
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(DesignTokens.notchSearchAccent)
                    Spacer()
                    Text(shortcut)
                        .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
                        .foregroundStyle(.white.opacity(0.6))
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Color.white.opacity(0.08), in: Capsule())
                }
                Text(title)
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(.white)
                    .lineLimit(1)
                Text(subtitle)
                    .font(.system(size: 10))
                    .foregroundStyle(.white.opacity(0.52))
                    .lineLimit(1)
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 9)
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
            .background(DesignTokens.notchCardFill, in: RoundedRectangle(cornerRadius: 12))
            .overlay(
                RoundedRectangle(cornerRadius: 12)
                    .stroke(Color.white.opacity(0.08), lineWidth: 0.8)
            )
        }
        .buttonStyle(.plain)
    }

    private func notchTopIconButton(
        systemName: String,
        help: String,
        isActive: Bool,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            Image(systemName: systemName)
                .font(.system(size: 11.5, weight: .medium))
                .foregroundStyle(isActive ? DesignTokens.notchSearchAccent : .white.opacity(0.75))
                .frame(width: 24, height: 22)
                .background(
                    isActive ? DesignTokens.notchSearchAccent.opacity(0.18) : Color.white.opacity(0.08),
                    in: RoundedRectangle(cornerRadius: 6)
                )
        }
        .buttonStyle(.plain)
        .help(help)
    }

    private func notchFilterPill(title: String, isSelected: Bool, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(title)
                .font(.system(size: 11, weight: isSelected ? .semibold : .regular))
                .foregroundStyle(isSelected ? .black : .white.opacity(0.75))
                .padding(.horizontal, 10)
                .frame(height: 22)
                .background(
                    isSelected ? Color.white : Color.white.opacity(0.08),
                    in: Capsule()
                )
        }
        .buttonStyle(.plain)
    }

    // MARK: - 3. 拖入收集目标态（虚线收集框）

    private var dropTargetPanelView: some View {
        let ear = DesignTokens.notchEarRadius
        let totalWidth = DesignTokens.notchDropWidth + ear * 2

        return VStack(spacing: 12) {
            Spacer(minLength: 10)
            RoundedRectangle(cornerRadius: 18)
                .strokeBorder(
                    DesignTokens.notchSearchAccent,
                    style: StrokeStyle(lineWidth: 1.8, dash: [7, 5])
                )
                .background(
                    RoundedRectangle(cornerRadius: 18)
                        .fill(DesignTokens.notchSearchAccent.opacity(0.10))
                )
                .overlay(
                    VStack(spacing: 8) {
                        Image(systemName: "arrow.down.to.line.circle.fill")
                            .font(.system(size: 28))
                            .foregroundStyle(DesignTokens.notchSearchAccent)
                        Text("松开即可收容到「\(store.libraryDisplayName)」")
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(.white)
                        Text("支持截图、图片文件、网页链接与文字片段；空文件与文件夹将自动安全跳过")
                            .font(.system(size: 11))
                            .foregroundStyle(.white.opacity(0.65))
                    }
                )
                .padding(.horizontal, 18 + ear)
                .padding(.bottom, 16)
        }
        .frame(width: totalWidth, height: DesignTokens.notchDropHeight)
        .background(
            NotchShape(
                topEarRadius: ear,
                bottomCornerRadius: 24
            )
            .fill(DesignTokens.notchBackground)
            .shadow(color: Color.black.opacity(0.42), radius: 16, y: 8)
        )
        .preferredColorScheme(.dark)
    }

    // MARK: - 4. 紧致灵动岛整理小条（约为展开态 28%~30% 高度，支持内联加标签/写备注/直达/撤回）

    private func organizeToastView(itemID: UUID) -> some View {
        let ear = DesignTokens.notchEarRadius
        let item = store.activeOrganizeItem
        let hasInlineEditor = activeOrganizeEditor != .none
        let panelHeight: CGFloat = hasInlineEditor ? 116 : DesignTokens.notchOrganizeHeight
        let totalWidth = DesignTokens.notchOrganizeWidth + ear * 2

        return VStack(spacing: 8) {
            HStack(spacing: 10) {
                if let item {
                    AssetThumbnailView(item: item, compact: true)
                        .frame(width: 42, height: 42)
                        .clipShape(RoundedRectangle(cornerRadius: 8))
                }

                VStack(alignment: .leading, spacing: 2) {
                    HStack(spacing: 5) {
                        Image(systemName: "checkmark.circle.fill")
                            .font(.system(size: 11))
                            .foregroundStyle(Color(hex: "#34D399"))
                        Text("已收容：\(item?.title ?? "新素材")")
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundStyle(.white)
                            .lineLimit(1)
                    }
                    HStack(spacing: 4) {
                        if let tags = item?.tags, !tags.isEmpty {
                            ForEach(tags.prefix(3), id: \.self) { tag in
                                Text("#\(tag)")
                                    .font(.system(size: 10))
                                    .foregroundStyle(DesignTokens.notchSearchAccent)
                            }
                        } else {
                            Text("暂未打标签 · 可顺手整理或直接忽略")
                                .font(.system(size: 10.5))
                                .foregroundStyle(.white.opacity(0.55))
                        }
                    }
                }

                Spacer(minLength: 4)

                HStack(spacing: 5) {
                    organizeActionChip(
                        icon: "tag",
                        title: "标签",
                        isActive: activeOrganizeEditor == .tag
                    ) {
                        activeOrganizeEditor = activeOrganizeEditor == .tag ? .none : .tag
                    }

                    organizeActionChip(
                        icon: "note.text",
                        title: "备注",
                        isActive: activeOrganizeEditor == .note
                    ) {
                        if let item {
                            organizeNoteDraft = item.note
                        }
                        activeOrganizeEditor = activeOrganizeEditor == .note ? .none : .note
                    }

                    organizeActionChip(icon: "arrow.up.forward.app", title: "打开", isActive: false) {
                        onSelectItemAndOpenMain(itemID)
                    }

                    organizeActionChip(icon: "arrow.uturn.backward", title: "撤回", isActive: false) {
                        store.undoJustCapturedItem(itemID)
                    }

                    Button {
                        store.dismissOrganizeToast()
                    } label: {
                        Image(systemName: "checkmark")
                            .font(.system(size: 11, weight: .bold))
                            .foregroundStyle(.black)
                            .frame(width: 24, height: 24)
                            .background(Color(hex: "#34D399"), in: Circle())
                    }
                    .buttonStyle(.plain)
                    .help("完成整理")
                }
            }
            .padding(.top, 14)

            if activeOrganizeEditor == .tag {
                HStack(spacing: 6) {
                    TextField("输入标签名，回车添加…", text: $organizeTagDraft)
                        .textFieldStyle(.plain)
                        .font(.system(size: 11.5))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 10)
                        .frame(height: 26)
                        .background(DesignTokens.notchCardFill, in: RoundedRectangle(cornerRadius: 7))
                        .overlay(
                            RoundedRectangle(cornerRadius: 7)
                                .stroke(DesignTokens.notchSearchAccent, lineWidth: 1)
                        )
                        .onSubmit {
                            store.addTag(organizeTagDraft, to: itemID)
                            organizeTagDraft = ""
                        }

                    Button("添加") {
                        store.addTag(organizeTagDraft, to: itemID)
                        organizeTagDraft = ""
                    }
                    .buttonStyle(.borderedProminent)
                    .tint(DesignTokens.notchSearchAccent)
                    .controlSize(.small)
                }
            } else if activeOrganizeEditor == .note {
                HStack(spacing: 6) {
                    TextField("补充一句备注或 Prompt 要点…", text: $organizeNoteDraft)
                        .textFieldStyle(.plain)
                        .font(.system(size: 11.5))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 10)
                        .frame(height: 26)
                        .background(DesignTokens.notchCardFill, in: RoundedRectangle(cornerRadius: 7))
                        .overlay(
                            RoundedRectangle(cornerRadius: 7)
                                .stroke(DesignTokens.notchSearchAccent, lineWidth: 1)
                        )
                        .onSubmit {
                            store.updateNote(for: itemID, note: organizeNoteDraft)
                            activeOrganizeEditor = .none
                        }

                    Button("保存") {
                        store.updateNote(for: itemID, note: organizeNoteDraft)
                        activeOrganizeEditor = .none
                    }
                    .buttonStyle(.borderedProminent)
                    .tint(DesignTokens.notchSearchAccent)
                    .controlSize(.small)
                }
            }
        }
        .padding(.horizontal, 16 + ear)
        .padding(.bottom, 12)
        .frame(width: totalWidth, height: panelHeight, alignment: .top)
        .background(
            NotchShape(
                topEarRadius: ear,
                bottomCornerRadius: 20
            )
            .fill(DesignTokens.notchBackground)
            .shadow(color: Color.black.opacity(0.38), radius: 14, y: 7)
        )
        .preferredColorScheme(.dark)
    }

    private func organizeActionChip(
        icon: String,
        title: String,
        isActive: Bool,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            HStack(spacing: 3) {
                Image(systemName: icon)
                    .font(.system(size: 10))
                Text(title)
                    .font(.system(size: 10.5, weight: .medium))
            }
            .foregroundStyle(isActive ? .black : .white.opacity(0.85))
            .padding(.horizontal, 8)
            .frame(height: 24)
            .background(
                isActive ? DesignTokens.notchSearchAccent : Color.white.opacity(0.11),
                in: Capsule()
            )
        }
        .buttonStyle(.plain)
    }
}
