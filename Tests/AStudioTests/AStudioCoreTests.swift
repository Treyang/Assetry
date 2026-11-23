import AStudioCore
import Foundation
import Testing

/// 为每个测试创建独立临时目录并在测试结束时自动清理，避免污染项目仓库或用户目录。
private func withTemporaryDirectory(_ body: (URL) throws -> Void) throws {
    let tempRoot = FileManager.default.temporaryDirectory
        .appendingPathComponent("astudio-tests-\(UUID().uuidString)", isDirectory: true)
    try FileManager.default.createDirectory(at: tempRoot, withIntermediateDirectories: true)
    defer {
        try? FileManager.default.removeItem(at: tempRoot)
    }
    try body(tempRoot)
}

// MARK: - 1. 自包含资源库路径与目录校验

@Test("资源库目录派生位置保持自包含")
func libraryLocationStaysSelfContained() {
    let customRoot = URL(fileURLWithPath: "/tmp/astudio-sample-library")
    let location = LibraryLocation(rootURL: customRoot)

    #expect(location.databaseURL.path == "/tmp/astudio-sample-library/astudio.sqlite")
    #expect(location.filesDirectoryURL.path == "/tmp/astudio-sample-library/files")
    #expect(location.databaseURL.deletingLastPathComponent() == location.rootURL)
}

@Test("目录路径初始化兼容带斜杠与不带斜杠输入")
func libraryLocationNormalizesTrailingSlash() {
    let plain = LibraryLocation(rootURL: URL(fileURLWithPath: "/tmp/astudio-a"))
    let dir = LibraryLocation(rootURL: URL(fileURLWithPath: "/tmp/astudio-a/", isDirectory: true))

    #expect(plain == dir)
    #expect(plain.rootURL.hasDirectoryPath)
}

@Test("目录校验准确区分空目录、已有库、非空非库目录、文件与不存在路径")
func directoryValidatorClassifiesAllStates() throws {
    try withTemporaryDirectory { root in
        // 1. 全新空目录（含 .DS_Store 仍视为空目录）
        let emptyDir = root.appendingPathComponent("empty", isDirectory: true)
        try FileManager.default.createDirectory(at: emptyDir, withIntermediateDirectories: true)
        try Data().write(to: emptyDir.appendingPathComponent(".DS_Store"))
        let emptyStatus = LibraryDirectoryValidator.validate(url: emptyDir)
        #expect(emptyStatus == .emptyDirectory(LibraryLocation(rootURL: emptyDir)))

        // 2. 已有 astudio 库目录（含 files/ 目录或 astudio.sqlite）
        let existingDir = root.appendingPathComponent("existing", isDirectory: true)
        try FileManager.default.createDirectory(at: existingDir.appendingPathComponent("files"), withIntermediateDirectories: true)
        let existingStatus = LibraryDirectoryValidator.validate(url: existingDir)
        #expect(existingStatus == .existingLibrary(LibraryLocation(rootURL: existingDir)))

        // 3. 含其他普通文件的非空目录（类似桌面/下载）
        let nonEmptyDir = root.appendingPathComponent("desktop-like", isDirectory: true)
        try FileManager.default.createDirectory(at: nonEmptyDir, withIntermediateDirectories: true)
        try Data("hello".utf8).write(to: nonEmptyDir.appendingPathComponent("note.txt"))
        try Data("world".utf8).write(to: nonEmptyDir.appendingPathComponent("report.pdf"))
        let nonEmptyStatus = LibraryDirectoryValidator.validate(url: nonEmptyDir)
        #expect(nonEmptyStatus == .nonEmptyNonLibrary(LibraryLocation(rootURL: nonEmptyDir), itemCount: 2))

        // 4. 指向单个文件而非目录
        let singleFile = nonEmptyDir.appendingPathComponent("note.txt")
        if case .notADirectory = LibraryDirectoryValidator.validate(url: singleFile) {
            // 符合预期
        } else {
            Issue.record("单个文件应返回 .notADirectory")
        }

        // 5. 不存在的路径
        let missingDir = root.appendingPathComponent("does-not-exist", isDirectory: true)
        if case .missing = LibraryDirectoryValidator.validate(url: missingDir) {
            // 符合预期
        } else {
            Issue.record("不存在路径应返回 .missing")
        }
    }
}

// MARK: - 2. LibraryStore 目录绑定、非空二次确认与推荐子目录

@Test("选中非空目录时触发二次确认，采纳推荐子目录后自动创建 astudio-library 并挂载")
@MainActor
func nonEmptyDirectoryConfirmationAndSubfolderCreation() throws {
    try withTemporaryDirectory { root in
        let busyFolder = root.appendingPathComponent("Downloads", isDirectory: true)
        try FileManager.default.createDirectory(at: busyFolder, withIntermediateDirectories: true)
        try Data("invoice".utf8).write(to: busyFolder.appendingPathComponent("invoice.pdf"))

        let store = LibraryStore(startWithDemo: false)
        let boundDirectly = store.selectDirectory(at: busyFolder)
        #expect(!boundDirectly)
        #expect(store.pendingNonEmptyConfirmationURL == LibraryLocation(rootURL: busyFolder).rootURL)
        #expect(store.pendingNonEmptyItemCount == 1)
        #expect(!store.hasActiveLibrary)

        // 采纳推荐方案：在 busyFolder 下新建 astudio-library 并挂载
        let boundSubfolder = store.createRecommendedSubfolderAndBind(under: busyFolder)
        #expect(boundSubfolder)
        #expect(store.hasActiveLibrary)
        #expect(!store.showOnboardingWindow)
        #expect(store.currentLocation?.displayName == LibraryDirectoryValidator.recommendedSubfolderName)
        #expect(FileManager.default.fileExists(atPath: store.currentLocation!.filesDirectoryURL.path))
    }
}

// MARK: - 3. 中文搜索（含 OCR 与多关键词 AND）、筛选与增删撤回

@Test("多关键词中文搜索可同时命中标题、备注、标签与图片 OCR 文字")
@MainActor
func chineseSearchMatchesAcrossAllFieldsAndOCR() {
    let store = LibraryStore(startWithDemo: true)

    // 搜图片 OCR 里的文字
    store.searchQuery = "分布式锁 WAL"
    #expect(store.filteredItems.count == 1)
    #expect(store.filteredItems.first?.title.contains("任务队列") == true)

    // 搜未打标筛选
    store.searchQuery = ""
    store.sidebarFilter = .untagged
    let allUntagged = store.filteredItems.allSatisfy(\.isUntagged)
    #expect(allUntagged)
    #expect(store.filteredItems.count == store.untaggedCount)

    // 搜不存在关键词返回空集而非崩溃
    store.sidebarFilter = .all
    store.searchQuery = "绝不可能命中的随机串9988"
    #expect(store.filteredItems.isEmpty)
}

@Test("文件与文本收容能正确过滤 0 字节文件、目录和空剪贴板，且支持一步撤回")
@MainActor
func ingestionGuardsAndUndoWorkProperly() throws {
    try withTemporaryDirectory { root in
        let store = LibraryStore(startWithDemo: true)
        let initialCount = store.totalCount

        // 1. 0 字节文件与目录均应跳过，不产生脏卡片
        let zeroByteFile = root.appendingPathComponent("empty.png")
        try Data().write(to: zeroByteFile)
        let subFolder = root.appendingPathComponent("subdir", isDirectory: true)
        try FileManager.default.createDirectory(at: subFolder, withIntermediateDirectories: true)

        let rejected = store.ingestFiles([zeroByteFile, subFolder], fromNotch: true)
        #expect(rejected.isEmpty)
        #expect(store.totalCount == initialCount)
        #expect(store.notchStatusHint?.contains("未发现有效文件") == true)

        // 2. 空剪贴板给出温和轻提示，不产生空白卡片
        let emptyPaste = store.ingestClipboardContent(text: "   \n ", imageURL: nil, hasUnsupportedOrEmpty: true, fromNotch: true)
        #expect(emptyPaste == nil)
        #expect(store.totalCount == initialCount)

        // 3. 合法链接与合法本地非空文本文件可正常收容，并切入刘海整理小条
        let linkItem = store.ingestTextOrURL("https://swift.org/documentation", fromNotch: true)
        #expect(linkItem?.kind == .link)
        #expect(store.notchState == .organizeToast(itemID: linkItem!.id))

        // 4. 在整理小条点击「撤回」可干净撤除刚收容项
        store.undoJustCapturedItem(linkItem!.id)
        #expect(store.totalCount == initialCount)
        #expect(store.notchState == .expanded)

        // 5. 常规删除 + 一步撤回
        let realFile = root.appendingPathComponent("snippet.md")
        try Data("# 测试想法\n支持真实文件读入".utf8).write(to: realFile)
        let created = store.ingestFiles([realFile], fromNotch: false)
        #expect(created.count == 1)
        let createdID = created[0].id
        #expect(store.totalCount == initialCount + 1)

        store.deleteItem(createdID)
        #expect(store.totalCount == initialCount)
        let restored = store.undoLastDelete()
        #expect(restored?.id == createdID)
        #expect(store.totalCount == initialCount + 1)
    }
}

// MARK: - 4. 刘海状态机与原型异常态无损流转

@Test("刘海状态机遵循钉住保护，且异常态演练切换后可无损还原与重连原文件")
@MainActor
func notchStateMachineAndAnomalyRecovery() throws {
    try withTemporaryDirectory { root in
        let store = LibraryStore(startWithDemo: true)
        let baselineCount = store.totalCount

        // 刘海展开 -> 钉住 -> 尝试移出收起不应收起 -> 强制收起归零
        store.expandNotch()
        #expect(store.notchState == .expanded)
        store.toggleNotchPin()
        #expect(store.isNotchPinned)
        store.collapseNotchIfUnpinned()
        #expect(store.notchState == .expanded)
        store.forceCollapseNotch()
        #expect(store.notchState == .collapsed)
        #expect(!store.isNotchPinned)

        // 切空库异常态后再切回正常状态，底层数据完全无损
        store.applyAnomalyMode(.emptyLibrary)
        #expect(store.items.isEmpty)
        store.applyAnomalyMode(.none)
        #expect(store.totalCount == baselineCount)

        // 切原文件缺失态 -> 使用真实文件重新关联 -> 该条目的缺失告警解除
        store.applyAnomalyMode(.missingFiles)
        let missingItem = try #require(store.items.first(where: { $0.fileHealth.isMissing }))
        let replacementFile = root.appendingPathComponent("recovered.png")
        try Data([0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A]).write(to: replacementFile)

        let relinked = store.relinkMissingFile(for: missingItem.id, newURL: replacementFile)
        #expect(relinked)
        let refreshed = try #require(store.items.first(where: { $0.id == missingItem.id }))
        #expect(!refreshed.fileHealth.isMissing)
        #expect(refreshed.localFileURL == replacementFile)
    }
}
