import AppKit
import AStudioCore
import SwiftUI

/// 管理三栏极简主窗口（`1100 × 720 pt`）：关窗仅隐藏保持刘海驻留，并处理 `Space` Quick Look 与 `⌘V` 粘贴。
@MainActor
final class MainWindowController: NSWindowController, NSWindowDelegate {
    private let store: LibraryStore
    private let onPasteClipboard: () -> Void
    private var localKeyMonitor: Any?

    init(
        store: LibraryStore,
        onSwitchLibrary: @escaping () -> Void,
        onPasteClipboard: @escaping () -> Void,
        onImportFiles: @escaping () -> Void,
        onRevealLibraryInFinder: @escaping () -> Void,
        onToggleNotchPreview: @escaping () -> Void,
        onRelinkMissingFile: @escaping (UUID) -> Void
    ) {
        self.store = store
        self.onPasteClipboard = onPasteClipboard

        let window = NSWindow(
            contentRect: NSRect(origin: .zero, size: DesignTokens.mainWindowSize),
            styleMask: [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView],
            backing: .buffered,
            defer: false
        )
        window.title = "astudio"
        window.titleVisibility = .hidden
        window.titlebarAppearsTransparent = true
        window.minSize = DesignTokens.mainWindowMinSize
        window.isReleasedWhenClosed = false
        window.backgroundColor = .white
        window.appearance = NSAppearance(named: .aqua)
        window.center()

        super.init(window: window)
        window.delegate = self

        let rootView = MainWindowView(
            store: store,
            onSwitchLibrary: onSwitchLibrary,
            onPasteClipboard: onPasteClipboard,
            onImportFiles: onImportFiles,
            onRevealLibraryInFinder: onRevealLibraryInFinder,
            onToggleNotchPreview: onToggleNotchPreview,
            onRelinkMissingFile: onRelinkMissingFile
        )
        let hostingView = NSHostingView(rootView: rootView)
        hostingView.translatesAutoresizingMaskIntoConstraints = false
        window.contentView = hostingView

        installKeyMonitor()
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func showAndFocus() {
        showWindow(nil)
        window?.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    func teardown() {
        if let localKeyMonitor {
            NSEvent.removeMonitor(localKeyMonitor)
            self.localKeyMonitor = nil
        }
    }

    /// 遵循已拍板方案 2B：关闭主窗口只隐藏，不退出应用，顶部刘海保持常驻待命。
    func windowShouldClose(_ sender: NSWindow) -> Bool {
        sender.orderOut(nil)
        return false
    }

    private func installKeyMonitor() {
        localKeyMonitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak self] event in
            guard let self, let window = self.window, window.isKeyWindow else {
                return event
            }

            let isEditingText = self.isTextInputFocused(in: window)

            // Esc：随时关闭 Quick Look 悬浮大图
            if event.keyCode == 53, self.store.quickLookItemID != nil {
                self.store.quickLookItemID = nil
                return nil
            }

            // Space：仅在焦点不在文本框/编辑器时切换 Quick Look，不干扰正常打字
            if event.keyCode == 49, event.modifierFlags.intersection(.deviceIndependentFlagsMask).isEmpty, !isEditingText {
                if self.store.quickLookItemID != nil {
                    self.store.quickLookItemID = nil
                    return nil
                } else if let selectedID = self.store.selectedItemID {
                    self.store.quickLookItemID = selectedID
                    return nil
                }
            }

            // I 键（无修饰键且未在打字）：切换右侧轻检查器显隐
            if event.charactersIgnoringModifiers?.lowercased() == "i",
               event.modifierFlags.intersection(.deviceIndependentFlagsMask).isEmpty,
               !isEditingText {
                self.store.isInspectorVisible.toggle()
                return nil
            }

            // ⌘V（未在输入框编辑时）：直接从剪贴板收容到库
            if event.charactersIgnoringModifiers?.lowercased() == "v",
               event.modifierFlags.intersection(.deviceIndependentFlagsMask) == [.command],
               !isEditingText {
                self.onPasteClipboard()
                return nil
            }

            return event
        }
    }

    private func isTextInputFocused(in window: NSWindow) -> Bool {
        guard let responder = window.firstResponder else { return false }
        if responder is NSTextView || responder is NSTextField {
            return true
        }
        return false
    }
}
