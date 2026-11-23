import AppKit
import AStudioCore
import SwiftUI

/// 管理首次存储路径引导及切换库的独立窗口。
@MainActor
final class OnboardingWindowController: NSWindowController {
    private let store: LibraryStore
    private let onOpenMainWindow: () -> Void
    private let onNotchSyncNeeded: () -> Void

    init(
        store: LibraryStore,
        onOpenMainWindow: @escaping () -> Void,
        onNotchSyncNeeded: @escaping () -> Void
    ) {
        self.store = store
        self.onOpenMainWindow = onOpenMainWindow
        self.onNotchSyncNeeded = onNotchSyncNeeded

        let window = NSWindow(
            contentRect: NSRect(x: 0, y: 0, width: 560, height: 420),
            styleMask: [.titled, .closable, .fullSizeContentView],
            backing: .buffered,
            defer: false
        )
        window.title = "astudio · 选择本地资产库"
        window.titleVisibility = .hidden
        window.titlebarAppearsTransparent = true
        window.isReleasedWhenClosed = false
        window.backgroundColor = .white
        window.center()

        super.init(window: window)

        let rootView = OnboardingView(
            store: store,
            onChooseFolder: { [weak self] in
                self?.presentFolderPicker()
            },
            onOpenMainWindow: { [weak self] in
                self?.close()
                self?.onNotchSyncNeeded()
                self?.onOpenMainWindow()
            }
        )
        let hostingView = NSHostingView(rootView: rootView)
        hostingView.translatesAutoresizingMaskIntoConstraints = false
        window.contentView = hostingView
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    /// 打开引导窗口并居中前置。
    func showAndFocus() {
        window?.center()
        showWindow(nil)
        window?.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    /// 弹出系统原生的文件夹选择器；支持选择已有目录或直接点“新建文件夹”。
    func presentFolderPicker() {
        let panel = NSOpenPanel()
        panel.title = "选择 astudio 资产库文件夹"
        panel.prompt = "选为资产库"
        panel.canChooseDirectories = true
        panel.canChooseFiles = false
        panel.canCreateDirectories = true
        panel.allowsMultipleSelection = false

        let handleSelection: (NSApplication.ModalResponse) -> Void = { [weak self] response in
            guard let self, response == .OK, let selectedURL = panel.url else { return }
            if self.store.selectDirectory(at: selectedURL) {
                self.close()
                self.onNotchSyncNeeded()
                self.onOpenMainWindow()
            }
        }

        if let window {
            panel.beginSheetModal(for: window, completionHandler: handleSelection)
        } else {
            handleSelection(panel.runModal())
        }
    }
}
