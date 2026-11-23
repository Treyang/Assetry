import AppKit
import AStudioCore
import Foundation
import Observation
import UniformTypeIdentifiers

/// 命令行启动参数：支持普通启动、直接进入示例体验库、默认展开刘海或强制打开引导窗。
struct LaunchOptions {
    let startWithDemo: Bool
    let expandNotchOnLaunch: Bool
    let forceOnboarding: Bool
    let isHealthCheck: Bool

    static func parse(arguments: [String] = CommandLine.arguments) -> LaunchOptions {
        let args = Set(arguments.dropFirst())
        return LaunchOptions(
            startWithDemo: args.contains("--demo"),
            expandNotchOnLaunch: args.contains("--expand-notch"),
            forceOnboarding: args.contains("--onboarding"),
            isHealthCheck: args.contains("--check")
        )
    }
}

/// 应用级协调器（NSApplicationDelegate）：遵循已拍板 2B 常规桌面应用形态，关主窗后刘海继续常驻。
@MainActor
final class AppCoordinator: NSObject, NSApplicationDelegate {
    private let options: LaunchOptions
    private let store: LibraryStore

    private var onboardingController: OnboardingWindowController?
    private var mainWindowController: MainWindowController?
    private var notchController: NotchWindowController?
    private var statusItem: NSStatusItem?

    init(options: LaunchOptions) {
        self.options = options
        let demoStart = options.startWithDemo && !options.forceOnboarding
        self.store = LibraryStore(startWithDemo: demoStart)
        super.init()
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        // 遵循已拍板 2B：保留 Dock 图标作为常规桌面应用
        NSApp.setActivationPolicy(.regular)
        setupMainMenu()
        setupStatusBarItem()
        setupWindowControllers()

        notchController?.show()

        if options.forceOnboarding || store.showOnboardingWindow {
            onboardingController?.showAndFocus()
        } else {
            mainWindowController?.showAndFocus()
        }

        if options.expandNotchOnLaunch {
            if !store.hasActiveLibrary {
                store.openDemoLibrary()
            }
            notchController?.expandAndPinForDemo()
        }

        observeOnboardingTrigger()
    }

    /// 点击 Dock 图标时重新唤起主窗口（若尚未绑库则唤起引导窗）。
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        if !flag {
            openPrimarySurface()
        }
        return true
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        // 关闭主窗口后仍保持驻留，让顶部刘海持续可用
        false
    }

    func applicationWillTerminate(_ notification: Notification) {
        notchController?.teardown()
        mainWindowController?.teardown()
    }

    // MARK: - 窗口装配与状态响应

    private func setupWindowControllers() {
        onboardingController = OnboardingWindowController(
            store: store,
            onOpenMainWindow: { [weak self] in
                self?.mainWindowController?.showAndFocus()
            },
            onNotchSyncNeeded: { [weak self] in
                self?.notchController?.refreshGeometry()
            }
        )

        mainWindowController = MainWindowController(
            store: store,
            onSwitchLibrary: { [weak self] in
                self?.openOnboardingWindow()
            },
            onPasteClipboard: { [weak self] in
                self?.pasteClipboardIntoLibrary(fromNotch: false)
            },
            onImportFiles: { [weak self] in
                self?.presentFileImportPanel(fromNotch: false)
            },
            onRevealLibraryInFinder: { [weak self] in
                self?.revealCurrentLibraryInFinder()
            },
            onToggleNotchPreview: { [weak self] in
                self?.toggleNotchPreview()
            },
            onRelinkMissingFile: { [weak self] itemID in
                self?.presentRelinkPanel(for: itemID)
            }
        )

        notchController = NotchWindowController(
            store: store,
            onOpenMainWindow: { [weak self] in
                self?.openPrimarySurface()
            },
            onSwitchLibrary: { [weak self] in
                self?.openOnboardingWindow()
            },
            onSelectItemAndOpenMain: { [weak self] itemID in
                guard let self else { return }
                self.store.selectedItemID = itemID
                self.store.sidebarFilter = .all
                self.openPrimarySurface()
            },
            onImportFiles: { [weak self] in
                self?.presentFileImportPanel(fromNotch: true)
            }
        )
    }

    private func observeOnboardingTrigger() {
        withObservationTracking {
            _ = store.showOnboardingWindow
        } onChange: { [weak self] in
            Task { @MainActor [weak self] in
                guard let self else { return }
                if self.store.showOnboardingWindow {
                    self.onboardingController?.showAndFocus()
                }
                self.observeOnboardingTrigger()
            }
        }
    }

    // MARK: - 核心用户动作

    private func openPrimarySurface() {
        if store.hasActiveLibrary {
            mainWindowController?.showAndFocus()
        } else {
            onboardingController?.showAndFocus()
        }
    }

    @objc private func openOnboardingWindow() {
        store.resetToOnboarding()
        onboardingController?.showAndFocus()
    }

    @objc private func openMainWindowAction() {
        openPrimarySurface()
    }

    @objc private func toggleNotchPreview() {
        if store.notchState == .collapsed {
            if !store.hasActiveLibrary {
                openOnboardingWindow()
                return
            }
            notchController?.expandAndPinForDemo()
        } else {
            store.forceCollapseNotch()
            notchController?.refreshGeometry()
        }
    }

    private func pasteClipboardIntoLibrary(fromNotch: Bool) {
        let payload = PasteboardHelper.readGeneralPasteboard()
        store.ingestClipboardContent(
            text: payload.text,
            imageURL: payload.imageURL,
            hasUnsupportedOrEmpty: payload.hasUnsupportedOrEmpty,
            fromNotch: fromNotch
        )
    }

    private func presentFileImportPanel(fromNotch: Bool) {
        guard store.hasActiveLibrary else {
            openOnboardingWindow()
            return
        }
        let panel = NSOpenPanel()
        panel.title = "选择要收容到 astudio 的文件"
        panel.prompt = "收容入库"
        panel.canChooseFiles = true
        panel.canChooseDirectories = false
        panel.allowsMultipleSelection = true
        panel.allowedContentTypes = [.image, .plainText, .pdf, .item]

        NSApp.activate(ignoringOtherApps: true)
        if panel.runModal() == .OK {
            store.ingestFiles(panel.urls, fromNotch: fromNotch)
        }
    }

    private func presentRelinkPanel(for itemID: UUID) {
        let panel = NSOpenPanel()
        panel.title = "重新定位缺失的原文件"
        panel.prompt = "重新关联"
        panel.canChooseFiles = true
        panel.canChooseDirectories = false
        panel.allowsMultipleSelection = false

        NSApp.activate(ignoringOtherApps: true)
        if panel.runModal() == .OK, let url = panel.url {
            store.relinkMissingFile(for: itemID, newURL: url)
        }
    }

    private func revealCurrentLibraryInFinder() {
        if let rootURL = store.currentLocation?.rootURL {
            NSWorkspace.shared.activateFileViewerSelecting([rootURL])
        } else {
            store.mainBannerToast = "当前是内存示例体验库，点击左侧库名即可切换并绑定真实的本地文件夹"
        }
    }

    // MARK: - 原生菜单栏与轻量状态栏备份入口

    private func setupMainMenu() {
        let mainMenu = NSMenu()

        // 应用主菜单
        let appMenuItem = NSMenuItem()
        let appMenu = NSMenu()
        appMenu.addItem(withTitle: "打开 astudio 主窗口", action: #selector(openMainWindowAction), keyEquivalent: "o")
        appMenu.addItem(withTitle: "展开 / 收起顶部刘海", action: #selector(toggleNotchPreview), keyEquivalent: "k")
        appMenu.addItem(withTitle: "切换或选择资产库目录…", action: #selector(openOnboardingWindow), keyEquivalent: "n")
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: "退出 astudio", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        appMenuItem.submenu = appMenu
        mainMenu.addItem(appMenuItem)

        // 标准编辑菜单（保证文本框内 ⌘C/⌘V/⌘X/⌘A/⌘Z 正常生效）
        let editMenuItem = NSMenuItem()
        let editMenu = NSMenu(title: "编辑")
        editMenu.addItem(withTitle: "撤销", action: Selector(("undo:")), keyEquivalent: "z")
        editMenu.addItem(withTitle: "重做", action: Selector(("redo:")), keyEquivalent: "Z")
        editMenu.addItem(.separator())
        editMenu.addItem(withTitle: "剪切", action: #selector(NSText.cut(_:)), keyEquivalent: "x")
        editMenu.addItem(withTitle: "拷贝", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        editMenu.addItem(withTitle: "粘贴", action: #selector(NSText.paste(_:)), keyEquivalent: "v")
        editMenu.addItem(withTitle: "全选", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        editMenuItem.submenu = editMenu
        mainMenu.addItem(editMenuItem)

        // 窗口菜单
        let windowMenuItem = NSMenuItem()
        let windowMenu = NSMenu(title: "窗口")
        windowMenu.addItem(withTitle: "关闭窗口（刘海保持常驻）", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        windowMenu.addItem(withTitle: "最小化", action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m")
        windowMenuItem.submenu = windowMenu
        mainMenu.addItem(windowMenuItem)

        NSApp.mainMenu = mainMenu
    }

    private func setupStatusBarItem() {
        let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        if let button = item.button {
            button.image = NSImage(
                systemSymbolName: "rectangle.topthird.inset.filled",
                accessibilityDescription: "astudio"
            )
        }
        let menu = NSMenu()
        menu.addItem(withTitle: "打开 astudio 主窗口", action: #selector(openMainWindowAction), keyEquivalent: "")
        menu.addItem(withTitle: "展开 / 收起顶部刘海", action: #selector(toggleNotchPreview), keyEquivalent: "")
        menu.addItem(withTitle: "切换资产库文件夹…", action: #selector(openOnboardingWindow), keyEquivalent: "")
        menu.addItem(.separator())
        menu.addItem(withTitle: "退出 astudio", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        item.menu = menu
        statusItem = item
    }
}
