import Foundation
import ImageIO
import Observation

/// 驱动 UI 先行原型全链路（目录绑定、刘海操作盘状态机、瀑布流筛选、检查器编辑与异常态切换）的状态仓库。
@MainActor
@Observable
public final class LibraryStore {
    // MARK: - 库路径与引导状态

    public private(set) var currentLocation: LibraryLocation?
    public private(set) var isDemoLibrary: Bool
    public private(set) var recentLocations: [LibraryLocation] = []
    public private(set) var isLibraryDisconnected: Bool = false
    public private(set) var disconnectedPathText: String?
    public private(set) var pendingNonEmptyConfirmationURL: URL?
    public private(set) var pendingNonEmptyItemCount: Int = 0
    public private(set) var onboardingErrorMessage: String?
    public var showOnboardingWindow: Bool

    // MARK: - 资产数据与筛选状态

    /// 真实底层资产列表（切换原型异常演示模式时不破坏此列表）。
    private var baseItems: [AssetItem]
    /// 在 `.missingFiles` 演示态中，记录已被用户点击“重连原文件”恢复的条目。
    private var relinkedInAnomalyIDs: Set<UUID> = []

    public var sidebarFilter: SidebarFilter = .all
    public var searchQuery: String = ""
    public var notchSearchQuery: String = ""
    public var notchFilterUntaggedOnly: Bool = false
    public var selectedItemID: UUID?
    public var isInspectorVisible: Bool = true
    public var isSidebarCollapsed: Bool = false
    public var quickLookItemID: UUID?
    public private(set) var anomalyMode: PrototypeAnomalyMode = .none

    // MARK: - 顶部刘海状态机

    public private(set) var notchState: NotchPresentationState = .collapsed
    public var isNotchPinned: Bool = false
    public var isNotchSearchExpanded: Bool = false
    public var isNotchQuickTextComposerOpen: Bool = false
    public var notchStatusHint: String?
    public var mainBannerToast: String?
    public private(set) var lastDeletedItem: (item: AssetItem, index: Int)?

    private let fileManager: FileManager

    /// 初始化原型状态仓库；`startWithDemo` 为 true 时直接加载示例体验库跳过引导窗。
    public init(startWithDemo: Bool = false, fileManager: FileManager = .default) {
        self.fileManager = fileManager
        if startWithDemo {
            let demoItems = MockAssetFixtures.sampleItems()
            self.baseItems = demoItems
            self.currentLocation = nil
            self.isDemoLibrary = true
            self.showOnboardingWindow = false
            self.selectedItemID = demoItems.first?.id
        } else {
            self.baseItems = []
            self.currentLocation = nil
            self.isDemoLibrary = false
            self.showOnboardingWindow = true
            self.selectedItemID = nil
        }
    }

    // MARK: - 计算视图状态

    /// 是否已完成库挂载（包含示例体验库或真实本地目录）。
    public var hasActiveLibrary: Bool {
        isDemoLibrary || currentLocation != nil
    }

    /// 供界面展示的库名称。
    public var libraryDisplayName: String {
        if isDemoLibrary {
            return "示例体验库"
        }
        return currentLocation?.displayName ?? "未选择资产库"
    }

    /// 供界面展示的库路径文案。
    public var libraryPathSubtitle: String {
        if isDemoLibrary {
            return "内存示例模式（未写入本地磁盘）"
        }
        return currentLocation?.rootURL.path ?? "尚未绑定文件夹"
    }

    /// 结合当前异常演练开关投影出的当前可见资产列表。
    public var items: [AssetItem] {
        switch anomalyMode {
        case .emptyLibrary:
            return []
        case .missingFiles:
            var remaining = 2
            return baseItems.map { item in
                guard item.kind == .image,
                      remaining > 0,
                      !relinkedInAnomalyIDs.contains(item.id) else {
                    return item
                }
                remaining -= 1
                var copy = item
                copy.fileHealth = .missingOriginal(expectedRelativePath: "files/2026-11/\(item.title).png")
                return copy
            }
        case .ocrProcessing:
            var remaining = 2
            return baseItems.map { item in
                guard item.kind == .image, remaining > 0 else {
                    return item
                }
                remaining -= 1
                var copy = item
                copy.ocrStatus = .processing
                return copy
            }
        case .none, .disconnectedLibrary, .permissionDenied:
            return baseItems
        }
    }

    /// 主窗口根据左侧栏与搜索框过滤后的结果。
    public var filteredItems: [AssetItem] {
        items.filter { item in
            matchesSidebarFilter(item) && Self.matches(item, query: searchQuery)
        }
    }

    /// 刘海悬浮操作盘内显示的最近/筛选结果。
    public var notchFilteredItems: [AssetItem] {
        items.filter { item in
            if notchFilterUntaggedOnly && !item.isUntagged {
                return false
            }
            return Self.matches(item, query: notchSearchQuery)
        }
    }

    /// 当前选中的资产条目（保证仅当在当前展示池存在时返回）。
    public var selectedItem: AssetItem? {
        guard let selectedItemID else { return nil }
        return items.first { $0.id == selectedItemID }
    }

    /// Quick Look 悬浮大图对应的资产条目。
    public var quickLookItem: AssetItem? {
        guard let quickLookItemID else { return nil }
        return items.first { $0.id == quickLookItemID }
    }

    /// 若处于整理小条状态，返回对应的刚收容条目。
    public var activeOrganizeItem: AssetItem? {
        guard case let .organizeToast(itemID) = notchState else { return nil }
        return items.first { $0.id == itemID }
    }

    /// 全部标签及出现次数（按频次降序、名称升序排列）。
    public var allTagsWithCounts: [(tag: String, count: Int)] {
        var counts: [String: Int] = [:]
        for item in items {
            for tag in item.tags {
                counts[tag, default: 0] += 1
            }
        }
        return counts
            .map { (tag: $0.key, count: $0.value) }
            .sorted { lhs, rhs in
                if lhs.count != rhs.count {
                    return lhs.count > rhs.count
                }
                return lhs.tag.localizedStandardCompare(rhs.tag) == .orderedAscending
            }
    }

    /// 当前库总条数。
    public var totalCount: Int { items.count }

    /// 尚未打标的条目数。
    public var untaggedCount: Int { items.filter(\.isUntagged).count }

    /// 按类型统计数量。
    public func count(for kind: AssetKind) -> Int {
        items.filter { $0.kind == kind }.count
    }

    /// 多关键词 AND 匹配（覆盖标题、备注、标签、来源 URL 及 OCR 正文）。
    public static func matches(_ item: AssetItem, query: String) -> Bool {
        let tokens = query
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .split(whereSeparator: \.isWhitespace)
            .map { String($0).lowercased() }

        guard !tokens.isEmpty else { return true }

        let searchableFields = [
            item.title,
            item.note,
            item.tags.joined(separator: " "),
            item.sourceURL ?? "",
            item.ocrStatus.extractedText ?? ""
        ]
        .joined(separator: "\n")
        .lowercased()

        return tokens.allSatisfy { searchableFields.contains($0) }
    }

    private func matchesSidebarFilter(_ item: AssetItem) -> Bool {
        switch sidebarFilter {
        case .all:
            return true
        case .untagged:
            return item.isUntagged
        case let .kind(kind):
            return item.kind == kind
        case let .tag(tag):
            return item.tags.contains(tag)
        }
    }

    // MARK: - 目录引导与切换库

    /// 进入内置示例体验库（含 10 条精选参考图、Prompt 与书签）。
    public func openDemoLibrary() {
        anomalyMode = .none
        isLibraryDisconnected = false
        disconnectedPathText = nil
        pendingNonEmptyConfirmationURL = nil
        pendingNonEmptyItemCount = 0
        onboardingErrorMessage = nil
        currentLocation = nil
        isDemoLibrary = true
        baseItems = MockAssetFixtures.sampleItems()
        sidebarFilter = .all
        searchQuery = ""
        selectedItemID = baseItems.first?.id
        showOnboardingWindow = false
        mainBannerToast = "已进入示例体验库：可随时拖入本机图片或点击顶部切回本地文件夹"
    }

    /// 选定本地文件夹作为资源库根目录；遇到非空非库目录时默认暂停并要求二次确认。
    @discardableResult
    public func selectDirectory(at url: URL, allowNonEmptyDirectly: Bool = false) -> Bool {
        let status = LibraryDirectoryValidator.validate(url: url, fileManager: fileManager)
        onboardingErrorMessage = nil

        switch status {
        case let .existingLibrary(location):
            bindLocation(location, isBrandNewEmpty: false)
            return true

        case let .emptyDirectory(location):
            do {
                try LibraryDirectoryValidator.prepareLibraryStructure(at: location, fileManager: fileManager)
            } catch {
                onboardingErrorMessage = "创建目录结构失败：\(error.localizedDescription)"
                return false
            }
            bindLocation(location, isBrandNewEmpty: true)
            return true

        case let .nonEmptyNonLibrary(location, itemCount):
            if allowNonEmptyDirectly {
                do {
                    try LibraryDirectoryValidator.prepareLibraryStructure(at: location, fileManager: fileManager)
                } catch {
                    onboardingErrorMessage = "初始化库目录失败：\(error.localizedDescription)"
                    return false
                }
                bindLocation(location, isBrandNewEmpty: false)
                return true
            }
            pendingNonEmptyConfirmationURL = location.rootURL
            pendingNonEmptyItemCount = itemCount
            return false

        case let .unreadableOrUnwritable(badURL):
            onboardingErrorMessage = "目录「\(badURL.lastPathComponent)」为只读或无访问权限，无法读写 astudio.sqlite，请重新选择或授予可写权限。"
            return false

        case let .missing(missingURL):
            onboardingErrorMessage = "找不到目录「\(missingURL.path)」，请确认硬盘已连接或重新选择文件夹。"
            return false

        case let .notADirectory(fileURL):
            onboardingErrorMessage = "「\(fileURL.lastPathComponent)」是单个文件而不是文件夹，请选择文件夹。"
            return false
        }
    }

    /// 取消非空目录二次确认弹窗。
    public func cancelPendingNonEmptyConfirmation() {
        pendingNonEmptyConfirmationURL = nil
        pendingNonEmptyItemCount = 0
    }

    /// 采纳建议，在非空父目录下创建 `astudio-library` 子目录并立即挂载。
    @discardableResult
    public func createRecommendedSubfolderAndBind(under parentURL: URL) -> Bool {
        let subfolderURL = LibraryDirectoryValidator.recommendedSubfolderURL(under: parentURL)
        let location = LibraryLocation(rootURL: subfolderURL)
        do {
            try LibraryDirectoryValidator.prepareLibraryStructure(at: location, fileManager: fileManager)
        } catch {
            onboardingErrorMessage = "无法在「\(parentURL.lastPathComponent)」下创建 astudio-library：\(error.localizedDescription)"
            return false
        }
        return selectDirectory(at: subfolderURL, allowNonEmptyDirectly: true)
    }

    /// 打开路径引导窗以切换库或重新定位失联目录。
    public func resetToOnboarding() {
        onboardingErrorMessage = nil
        pendingNonEmptyConfirmationURL = nil
        pendingNonEmptyItemCount = 0
        showOnboardingWindow = true
    }

    /// 为空库一键灌入示例灵感数据，方便用户体验瀑布流与检索功能。
    public func loadSampleItemsIntoCurrentLibrary() {
        anomalyMode = .none
        baseItems = MockAssetFixtures.sampleItems()
        selectedItemID = baseItems.first?.id
        sidebarFilter = .all
        mainBannerToast = "已填充 10 条示例灵感资产"
    }

    private func bindLocation(_ location: LibraryLocation, isBrandNewEmpty: Bool) {
        anomalyMode = .none
        isLibraryDisconnected = false
        disconnectedPathText = nil
        pendingNonEmptyConfirmationURL = nil
        pendingNonEmptyItemCount = 0
        onboardingErrorMessage = nil

        currentLocation = location
        isDemoLibrary = false
        showOnboardingWindow = false

        recentLocations.removeAll { $0 == location }
        recentLocations.insert(location, at: 0)
        if recentLocations.count > 5 {
            recentLocations = Array(recentLocations.prefix(5))
        }

        if isBrandNewEmpty {
            baseItems = []
            selectedItemID = nil
            mainBannerToast = "已挂载全新空库：\(location.displayName)（可拖入文件或点空态按钮先灌入示例素材）"
        } else {
            let discovered = scanExistingImagesIfAny(in: location)
            baseItems = discovered.isEmpty ? MockAssetFixtures.sampleItems() : discovered
            selectedItemID = baseItems.first?.id
            mainBannerToast = "已挂载资产库：\(location.displayName)"
        }
    }

    /// 若已有库目录 `files/` 下存在真实图片文件，则在原型态下先行读取展示，未扫描到时回落到示例素材。
    private func scanExistingImagesIfAny(in location: LibraryLocation) -> [AssetItem] {
        guard let enumerator = fileManager.enumerator(
            at: location.filesDirectoryURL,
            includingPropertiesForKeys: [.fileSizeKey, .isRegularFileKey],
            options: [.skipsHiddenFiles]
        ) else {
            return []
        }

        var collected: [AssetItem] = []
        for case let fileURL as URL in enumerator {
            guard Self.isSupportedImageExtension(fileURL.pathExtension) else { continue }
            if let item = makeFileAssetItem(from: fileURL) {
                collected.append(item)
            }
            if collected.count >= 24 { break }
        }
        return collected
    }

    // MARK: - 原型异常演示开关

    /// 切换原型期异常演练态，始终保留底层 `baseItems` 以便切回 `.none` 后无损恢复。
    public func applyAnomalyMode(_ mode: PrototypeAnomalyMode) {
        anomalyMode = mode
        relinkedInAnomalyIDs.removeAll()

        switch mode {
        case .none:
            isLibraryDisconnected = false
            disconnectedPathText = nil
            onboardingErrorMessage = nil
            mainBannerToast = "已恢复正常视图状态"

        case .emptyLibrary:
            isLibraryDisconnected = false
            onboardingErrorMessage = nil
            selectedItemID = nil
            quickLookItemID = nil
            mainBannerToast = "正在演练「空库空态」：切回正常状态即可还原"

        case .disconnectedLibrary:
            isLibraryDisconnected = true
            disconnectedPathText = currentLocation?.rootURL.path ?? "/Volumes/Samsung-T7/astudio-vault"
            mainBannerToast = "正在演练「外接盘失联」：绝不静默覆盖或另建空库"

        case .permissionDenied:
            isLibraryDisconnected = false
            onboardingErrorMessage = "模拟异常：所选目录「/System/Library/ReadOnly」为只读权限，无法写入 astudio.sqlite，请重新选择或授权可写目录。"
            showOnboardingWindow = true

        case .missingFiles:
            isLibraryDisconnected = false
            onboardingErrorMessage = nil
            if let firstMissing = items.first(where: { $0.fileHealth.isMissing }) {
                selectedItemID = firstMissing.id
            }
            mainBannerToast = "正在演练「原文件缺失」：已保留备注与 OCR 文字，可在右侧检查器点重连"

        case .ocrProcessing:
            isLibraryDisconnected = false
            onboardingErrorMessage = nil
            if let firstProcessing = items.first(where: { $0.ocrStatus == .processing }) {
                selectedItemID = firstProcessing.id
            }
            mainBannerToast = "正在演练「OCR 识别中」：顶部卡片显示后台识别徽标"
        }
    }

    // MARK: - 收容输入（拖放 / 剪贴板 / 文本与链接）

    /// 将用户拖入或选中的本机文件收容入库；自动跳过目录、缺失路径与 0 字节文件。
    @discardableResult
    public func ingestFiles(_ urls: [URL], fromNotch: Bool) -> [AssetItem] {
        guard ensureLibraryReadyForIngestion(fromNotch: fromNotch) else {
            return []
        }

        var created: [AssetItem] = []
        var skippedCount = 0

        for url in urls {
            if let item = makeFileAssetItem(from: url) {
                created.append(item)
            } else {
                skippedCount += 1
            }
        }

        guard !created.isEmpty else {
            let message = "未发现有效文件（已跳过文件夹、失效路径或 0 字节空文件），未创建空卡片"
            if fromNotch {
                notchStatusHint = message
                if notchState == .dropTarget {
                    notchState = .expanded
                }
            } else {
                mainBannerToast = message
            }
            return []
        }

        if anomalyMode == .emptyLibrary {
            anomalyMode = .none
        }

        for item in created.reversed() {
            baseItems.insert(item, at: 0)
        }

        let latest = created[0]
        selectedItemID = latest.id
        sidebarFilter = .all

        if skippedCount > 0 {
            let msg = "已收容 \(created.count) 项，自动跳过 \(skippedCount) 个无效项"
            if fromNotch { notchStatusHint = msg } else { mainBannerToast = msg }
        } else {
            let msg = created.count == 1 ? "已收容：\(latest.title)" : "已批量收容 \(created.count) 项素材"
            if fromNotch { notchStatusHint = nil } else { mainBannerToast = msg }
        }

        if fromNotch {
            isNotchQuickTextComposerOpen = false
            notchState = .organizeToast(itemID: latest.id)
        }

        return created
    }

    /// 收容纯文本或 http/https 链接；空白输入直接拒绝且不产生脏卡片。
    @discardableResult
    public func ingestTextOrURL(_ rawText: String, fromNotch: Bool) -> AssetItem? {
        guard ensureLibraryReadyForIngestion(fromNotch: fromNotch) else {
            return nil
        }

        let trimmed = rawText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            let message = "输入内容为空，未创建空白卡片"
            if fromNotch { notchStatusHint = message } else { mainBannerToast = message }
            return nil
        }

        if anomalyMode == .emptyLibrary {
            anomalyMode = .none
        }

        let newItem: AssetItem
        if let detectedURL = Self.parseHTTPURL(from: trimmed) {
            let host = detectedURL.host ?? "网页链接"
            let pathTail = detectedURL.lastPathComponent
            let title = (pathTail.isEmpty || pathTail == "/") ? host : "\(host) · \(pathTail)"
            newItem = AssetItem(
                title: String(title.prefix(48)),
                kind: .link,
                note: trimmed,
                tags: [],
                sourceURL: detectedURL.absoluteString,
                ocrStatus: .notApplicable,
                fileHealth: .healthy,
                aspectRatio: 1.38,
                dimensionsText: "网页书签",
                fileSizeText: "—",
                mockVisualStyle: .uiWireframe,
                accentHex: "#0284C7"
            )
        } else {
            let firstLine = trimmed
                .split(whereSeparator: \.isNewline)
                .first
                .map(String.init) ?? trimmed
            let truncatedTitle = firstLine.count > 28 ? String(firstLine.prefix(28)) + "…" : firstLine
            newItem = AssetItem(
                title: truncatedTitle,
                kind: .text,
                note: trimmed,
                tags: [],
                sourceURL: nil,
                ocrStatus: .notApplicable,
                fileHealth: .healthy,
                aspectRatio: 1.18,
                dimensionsText: "\(trimmed.count) 字",
                fileSizeText: "\(max(1, trimmed.utf8.count / 1024)) KB",
                mockVisualStyle: .typographicQuote,
                accentHex: "#0D9384"
            )
        }

        baseItems.insert(newItem, at: 0)
        selectedItemID = newItem.id
        sidebarFilter = .all

        if fromNotch {
            isNotchQuickTextComposerOpen = false
            notchStatusHint = nil
            notchState = .organizeToast(itemID: newItem.id)
        } else {
            mainBannerToast = "已收容：\(newItem.title)"
        }

        return newItem
    }

    /// 统一处理来自系统剪贴板或单测的粘贴内容（图片临时文件优先，其次文本/URL；为空则温和提示）。
    @discardableResult
    public func ingestClipboardContent(
        text: String?,
        imageURL: URL?,
        hasUnsupportedOrEmpty: Bool,
        fromNotch: Bool
    ) -> AssetItem? {
        guard ensureLibraryReadyForIngestion(fromNotch: fromNotch) else {
            return nil
        }

        if let imageURL, let item = ingestFiles([imageURL], fromNotch: fromNotch).first {
            return item
        }

        if let text, !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            return ingestTextOrURL(text, fromNotch: fromNotch)
        }

        if hasUnsupportedOrEmpty || (text == nil && imageURL == nil) {
            let msg = "剪贴板里现在没有可收容的图片、文字或链接"
            if fromNotch { notchStatusHint = msg } else { mainBannerToast = msg }
        }
        return nil
    }

    private func ensureLibraryReadyForIngestion(fromNotch: Bool) -> Bool {
        guard hasActiveLibrary else {
            showOnboardingWindow = true
            let msg = "请先选定一个文件夹作为资产库，再开始收集内容"
            if fromNotch {
                notchStatusHint = msg
                notchState = .collapsed
            } else {
                onboardingErrorMessage = msg
            }
            return false
        }
        if isLibraryDisconnected {
            let msg = "当前资产库路径已失联，请先重新定位目录或切换库"
            if fromNotch { notchStatusHint = msg } else { mainBannerToast = msg }
            return false
        }
        return true
    }

    // MARK: - 资产编辑、重连与删除撤回

    public func updateTitle(for id: UUID, title: String) {
        let trimmed = title.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        mutateBaseItem(id: id) { $0.title = trimmed }
    }

    public func updateNote(for id: UUID, note: String) {
        mutateBaseItem(id: id) { $0.note = note }
    }

    public func updateSourceURL(for id: UUID, sourceURL: String) {
        let trimmed = sourceURL.trimmingCharacters(in: .whitespacesAndNewlines)
        mutateBaseItem(id: id) { $0.sourceURL = trimmed.isEmpty ? nil : trimmed }
    }

    public func addTag(_ rawTag: String, to id: UUID) {
        let clean = rawTag.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !clean.isEmpty else { return }
        mutateBaseItem(id: id) { item in
            if !item.tags.contains(where: { $0.caseInsensitiveCompare(clean) == .orderedSame }) {
                item.tags.append(clean)
            }
        }
    }

    public func removeTag(_ tag: String, from id: UUID) {
        mutateBaseItem(id: id) { item in
            item.tags.removeAll { $0 == tag }
        }
        if case let .tag(activeTag) = sidebarFilter,
           !items.contains(where: { $0.tags.contains(activeTag) }) {
            sidebarFilter = .all
        }
    }

    /// 重新关联原文件缺失的条目，清除异常占位状态。
    @discardableResult
    public func relinkMissingFile(for id: UUID, newURL: URL) -> Bool {
        var isDir: ObjCBool = false
        guard fileManager.fileExists(atPath: newURL.path, isDirectory: &isDir), !isDir.boolValue else {
            mainBannerToast = "所选文件不存在或是一个文件夹，无法重连"
            return false
        }

        relinkedInAnomalyIDs.insert(id)
        let attrs = readImageMetadata(from: newURL)
        mutateBaseItem(id: id) { item in
            item.localFileURL = newURL
            item.fileHealth = .healthy
            if let aspectRatio = attrs.aspectRatio {
                item.aspectRatio = aspectRatio
            }
            if let dimensionsText = attrs.dimensionsText {
                item.dimensionsText = dimensionsText
            }
            if let fileSizeText = attrs.fileSizeText {
                item.fileSizeText = fileSizeText
            }
        }
        mainBannerToast = "已重新关联原文件：\(newURL.lastPathComponent)"
        return true
    }

    /// 删除指定资产并保留一步撤回缓冲。
    public func deleteItem(_ id: UUID) {
        guard let index = baseItems.firstIndex(where: { $0.id == id }) else { return }
        let removed = baseItems.remove(at: index)
        lastDeletedItem = (removed, index)

        if selectedItemID == id {
            let nextIndex = min(index, max(0, baseItems.count - 1))
            selectedItemID = baseItems.indices.contains(nextIndex) ? baseItems[nextIndex].id : nil
        }
        if quickLookItemID == id {
            quickLookItemID = nil
        }
        if case let .organizeToast(toastID) = notchState, toastID == id {
            notchState = .expanded
        }
        mainBannerToast = "已移除「\(removed.title)」"
    }

    /// 撤回上一次删除（常用于刘海整理小条点击「撤回」或误删恢复）。
    @discardableResult
    public func undoLastDelete() -> AssetItem? {
        guard let snapshot = lastDeletedItem else { return nil }
        lastDeletedItem = nil
        let targetIndex = min(snapshot.index, baseItems.count)
        baseItems.insert(snapshot.item, at: targetIndex)
        selectedItemID = snapshot.item.id
        mainBannerToast = "已恢复「\(snapshot.item.title)」"
        return snapshot.item
    }

    /// 刚从刘海收容并立即点击整理小条的「撤回」：把刚建条目撤除并回到展开态。
    public func undoJustCapturedItem(_ id: UUID) {
        guard let index = baseItems.firstIndex(where: { $0.id == id }) else { return }
        let removed = baseItems.remove(at: index)
        lastDeletedItem = nil
        if selectedItemID == id {
            selectedItemID = baseItems.first?.id
        }
        notchState = .expanded
        notchStatusHint = "已撤回刚收容的「\(removed.title)」"
    }

    // MARK: - 刘海交互状态控制

    public func expandNotch() {
        guard hasActiveLibrary else {
            showOnboardingWindow = true
            notchStatusHint = "请先选择或体验一个资产库"
            return
        }
        if case .organizeToast = notchState {
            return
        }
        notchState = .expanded
    }

    public func collapseNotchIfUnpinned() {
        guard !isNotchPinned else { return }
        isNotchSearchExpanded = false
        isNotchQuickTextComposerOpen = false
        notchStatusHint = nil
        notchState = .collapsed
    }

    public func forceCollapseNotch() {
        isNotchPinned = false
        isNotchSearchExpanded = false
        isNotchQuickTextComposerOpen = false
        notchStatusHint = nil
        notchState = .collapsed
    }

    public func enterNotchDropTarget() {
        guard hasActiveLibrary else {
            showOnboardingWindow = true
            return
        }
        notchState = .dropTarget
    }

    public func exitNotchDropTarget() {
        guard notchState == .dropTarget else { return }
        notchState = isNotchPinned ? .expanded : .collapsed
    }

    public func toggleNotchPin() {
        isNotchPinned.toggle()
        if isNotchPinned && notchState == .collapsed {
            notchState = .expanded
        }
    }

    public func dismissOrganizeToast() {
        guard case .organizeToast = notchState else { return }
        notchState = .expanded
    }

    // MARK: - 内部文件构造辅助

    private func mutateBaseItem(id: UUID, update: (inout AssetItem) -> Void) {
        guard let index = baseItems.firstIndex(where: { $0.id == id }) else { return }
        update(&baseItems[index])
        baseItems[index].updatedAt = Date()
    }

    private func makeFileAssetItem(from url: URL) -> AssetItem? {
        var isDirectory: ObjCBool = false
        guard fileManager.fileExists(atPath: url.path, isDirectory: &isDirectory),
              !isDirectory.boolValue else {
            return nil
        }

        let values = try? url.resourceValues(forKeys: [.fileSizeKey])
        let byteSize = values?.fileSize ?? 0
        guard byteSize > 0 else {
            return nil
        }

        let ext = url.pathExtension.lowercased()
        let title = url.deletingPathExtension().lastPathComponent
        let sizeText = Self.formatByteCount(byteSize)

        if Self.isSupportedImageExtension(ext) {
            let imageMeta = readImageMetadata(from: url)
            return AssetItem(
                title: title.isEmpty ? url.lastPathComponent : title,
                kind: .image,
                note: "本机拖入图片：\(url.lastPathComponent)",
                tags: [],
                sourceURL: nil,
                ocrStatus: .ready("已入库等待 Vision 识字（原型态：\(url.lastPathComponent)）"),
                fileHealth: .healthy,
                aspectRatio: imageMeta.aspectRatio ?? 1.28,
                dimensionsText: imageMeta.dimensionsText ?? "本地图片",
                fileSizeText: sizeText,
                localFileURL: url,
                mockVisualStyle: .warmPhotography,
                accentHex: "#0D9384"
            )
        }

        // 文本类小文件顺手摘录前几百字作备注预览
        var noteText = "本机文件：\(url.path)"
        if ["txt", "md", "markdown", "json", "swift", "py", "ts", "js", "csv"].contains(ext),
           let content = try? String(contentsOf: url, encoding: .utf8) {
            noteText = String(content.prefix(600))
        }

        return AssetItem(
            title: url.lastPathComponent,
            kind: .text,
            note: noteText,
            tags: [],
            sourceURL: url.absoluteString,
            ocrStatus: .notApplicable,
            fileHealth: .healthy,
            aspectRatio: 1.24,
            dimensionsText: ext.isEmpty ? "本地文档" : ext.uppercased(),
            fileSizeText: sizeText,
            localFileURL: url,
            mockVisualStyle: .codeSnippetShot,
            accentHex: "#059669"
        )
    }

    private func readImageMetadata(from url: URL) -> (aspectRatio: Double?, dimensionsText: String?, fileSizeText: String?) {
        let sizeBytes = (try? url.resourceValues(forKeys: [.fileSizeKey]).fileSize) ?? 0
        let sizeText = sizeBytes > 0 ? Self.formatByteCount(sizeBytes) : nil

        guard let source = CGImageSourceCreateWithURL(url as CFURL, nil),
              let props = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any],
              let width = props[kCGImagePropertyPixelWidth] as? Double,
              let height = props[kCGImagePropertyPixelHeight] as? Double,
              width > 0, height > 0 else {
            return (nil, nil, sizeText)
        }

        let ratio = min(max(width / height, 0.55), 2.1)
        return (ratio, "\(Int(width)) × \(Int(height))", sizeText)
    }

    private static func isSupportedImageExtension(_ ext: String) -> Bool {
        ["png", "jpg", "jpeg", "webp", "heic", "heif", "tiff", "tif", "gif", "bmp"].contains(ext.lowercased())
    }

    private static func parseHTTPURL(from text: String) -> URL? {
        let lower = text.lowercased()
        guard lower.hasPrefix("http://") || lower.hasPrefix("https://"),
              !text.contains(where: \.isWhitespace),
              let url = URL(string: text),
              url.host != nil else {
            return nil
        }
        return url
    }

    private static func formatByteCount(_ bytes: Int) -> String {
        if bytes < 1024 { return "\(bytes) B" }
        let kb = Double(bytes) / 1024.0
        if kb < 1024 { return "\(Int(kb.rounded())) KB" }
        return String(format: "%.1f MB", kb / 1024.0)
    }
}
