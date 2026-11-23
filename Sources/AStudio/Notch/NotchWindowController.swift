import AppKit
import AStudioCore
import Observation
import SwiftUI

/// 原生无边框置顶刘海宿主面板：仅在搜索/输入时才允许获取键盘焦点，收起后立即归还焦点不打扰其他软件。
@MainActor
private final class NotchPanel: NSPanel {
    var allowsKeyFocus: Bool = false

    override var canBecomeKey: Bool {
        allowsKeyFocus
    }

    override var canBecomeMain: Bool {
        false
    }
}

/// 承载 SwiftUI 刘海内容的自定义容器：统一负责悬停热区追踪（200 ms 延迟）与系统级拖拽文件/文本接入。
@MainActor
private final class NotchHostingContainerView: NSView {
    var onHoverEntered: (() -> Void)?
    var onHoverExited: (() -> Void)?
    var onDragEntered: (() -> Void)?
    var onDragExited: (() -> Void)?
    var onDropPayload: ((_ fileURLs: [URL], _ texts: [String]) -> Bool)?

    private var trackingAreaRef: NSTrackingArea?

    override init(frame frameRect: NSRect) {
        super.init(frame: frameRect)
        registerForDraggedTypes([.fileURL, .URL, .string, .tiff, .png])
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let trackingAreaRef {
            removeTrackingArea(trackingAreaRef)
        }
        let area = NSTrackingArea(
            rect: bounds,
            options: [.mouseEnteredAndExited, .activeAlways, .inVisibleRect],
            owner: self,
            userInfo: nil
        )
        addTrackingArea(area)
        trackingAreaRef = area
    }

    override func mouseEntered(with event: NSEvent) {
        super.mouseEntered(with: event)
        onHoverEntered?()
    }

    override func mouseExited(with event: NSEvent) {
        super.mouseExited(with: event)
        onHoverExited?()
    }

    override func draggingEntered(_ sender: NSDraggingInfo) -> NSDragOperation {
        onDragEntered?()
        return .copy
    }

    override func draggingUpdated(_ sender: NSDraggingInfo) -> NSDragOperation {
        .copy
    }

    override func draggingExited(_ sender: NSDraggingInfo?) {
        onDragExited?()
    }

    override func performDragOperation(_ sender: NSDraggingInfo) -> Bool {
        let payloads = PasteboardHelper.extractPayloads(from: sender)
        return onDropPayload?(payloads.fileURLs, payloads.texts) ?? false
    }
}

/// 管理屏幕顶部刘海悬浮窗的几何贴合、悬停延时展开、移出自动收起与拖放收容。
@MainActor
final class NotchWindowController {
    private let store: LibraryStore
    private let panel: NotchPanel
    private let containerView: NotchHostingContainerView
    private let hostingView: NSHostingView<NotchContentView>

    private let onOpenMainWindow: () -> Void
    private let onSwitchLibrary: () -> Void
    private let onSelectItemAndOpenMain: (UUID) -> Void
    private let onImportFiles: () -> Void

    private var hoverExpandWorkItem: DispatchWorkItem?
    private var hoverCollapseWorkItem: DispatchWorkItem?
    private var globalDragMonitor: Any?
    private var screenChangeObserver: NSObjectProtocol?
    private var isPointerInsidePanel: Bool = false

    init(
        store: LibraryStore,
        onOpenMainWindow: @escaping () -> Void,
        onSwitchLibrary: @escaping () -> Void,
        onSelectItemAndOpenMain: @escaping (UUID) -> Void,
        onImportFiles: @escaping () -> Void
    ) {
        self.store = store
        self.onOpenMainWindow = onOpenMainWindow
        self.onSwitchLibrary = onSwitchLibrary
        self.onSelectItemAndOpenMain = onSelectItemAndOpenMain
        self.onImportFiles = onImportFiles

        let initialRect = Self.targetFrame(for: .collapsed, on: Self.targetScreen())
        self.panel = NotchPanel(
            contentRect: initialRect,
            styleMask: [.borderless, .nonactivatingPanel],
            backing: .buffered,
            defer: false
        )
        self.containerView = NotchHostingContainerView(frame: NSRect(origin: .zero, size: initialRect.size))

        let hasPhysicalNotch = Self.screenHasPhysicalNotch(Self.targetScreen())
        var focusCallback: ((Bool) -> Void)?
        var pasteCallback: (() -> Void)?

        let rootView = NotchContentView(
            store: store,
            hasPhysicalNotch: hasPhysicalNotch,
            onPasteClipboard: { pasteCallback?() },
            onImportFiles: onImportFiles,
            onOpenMainWindow: onOpenMainWindow,
            onSwitchLibrary: onSwitchLibrary,
            onSelectItemAndOpenMain: onSelectItemAndOpenMain,
            onFocusRequirementChanged: { needsFocus in
                focusCallback?(needsFocus)
            }
        )
        self.hostingView = NSHostingView(rootView: rootView)

        configurePanel()
        configureContainer()

        focusCallback = { [weak self] needsFocus in
            self?.updatePanelKeyboardFocus(allowsFocus: needsFocus)
        }
        pasteCallback = { [weak self] in
            self?.handlePasteFromClipboard()
        }

        installMonitors()
        startObservingNotchState()
    }

    /// 显示顶部刘海悬浮层（未绑库时也保持药丸可见，触碰即呼出引导窗）。
    func show() {
        syncPanelFrame()
        panel.orderFrontRegardless()
    }

    /// 当屏幕配置变化或绑库状态变化时刷新位置与视觉。
    func refreshGeometry() {
        syncPanelFrame()
        panel.orderFrontRegardless()
    }

    /// 供主窗口或调试参数一键展开并钉住刘海。
    func expandAndPinForDemo() {
        store.isNotchPinned = true
        store.expandNotch()
        syncPanelFrame()
        panel.orderFrontRegardless()
    }

    /// 清理全局监听与通知观察者。
    func teardown() {
        hoverExpandWorkItem?.cancel()
        hoverCollapseWorkItem?.cancel()
        if let globalDragMonitor {
            NSEvent.removeMonitor(globalDragMonitor)
            self.globalDragMonitor = nil
        }
        if let screenChangeObserver {
            NotificationCenter.default.removeObserver(screenChangeObserver)
            self.screenChangeObserver = nil
        }
        panel.orderOut(nil)
    }

    // MARK: - 内部装配与事件桥接

    private func configurePanel() {
        panel.level = .statusBar
        panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .stationary, .ignoresCycle]
        panel.isOpaque = false
        panel.backgroundColor = .clear
        panel.hasShadow = false
        panel.isMovableByWindowBackground = false
        panel.hidesOnDeactivate = false
        panel.animationBehavior = .none
        panel.contentView = containerView
    }

    private func configureContainer() {
        containerView.autoresizingMask = [.width, .height]
        hostingView.translatesAutoresizingMaskIntoConstraints = false
        containerView.addSubview(hostingView)

        NSLayoutConstraint.activate([
            hostingView.leadingAnchor.constraint(equalTo: containerView.leadingAnchor),
            hostingView.trailingAnchor.constraint(equalTo: containerView.trailingAnchor),
            hostingView.topAnchor.constraint(equalTo: containerView.topAnchor),
            hostingView.bottomAnchor.constraint(equalTo: containerView.bottomAnchor)
        ])

        containerView.onHoverEntered = { [weak self] in
            self?.handlePointerEntered()
        }
        containerView.onHoverExited = { [weak self] in
            self?.handlePointerExited()
        }
        containerView.onDragEntered = { [weak self] in
            self?.handleDragEntered()
        }
        containerView.onDragExited = { [weak self] in
            self?.handleDragExited()
        }
        containerView.onDropPayload = { [weak self] fileURLs, texts in
            self?.handleDrop(fileURLs: fileURLs, texts: texts) ?? false
        }
    }

    private func installMonitors() {
        screenChangeObserver = NotificationCenter.default.addObserver(
            forName: NSApplication.didChangeScreenParametersNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            Task { @MainActor [weak self] in
                self?.syncPanelFrame()
            }
        }

        // 当用户从 Finder 或浏览器拖拽内容靠近屏幕顶边中央热区时，提前展开拖入目标框
        globalDragMonitor = NSEvent.addGlobalMonitorForEvents(matching: [.leftMouseDragged]) { [weak self] _ in
            Task { @MainActor [weak self] in
                self?.checkDragProximityToTopEdge()
            }
        }
    }

    /// 通过 `withObservationTracking` 持续响应 `store.notchState` 变化并实时同步面板尺寸。
    private func startObservingNotchState() {
        withObservationTracking {
            _ = store.notchState
        } onChange: { [weak self] in
            Task { @MainActor [weak self] in
                guard let self else { return }
                self.syncPanelFrame()
                if self.store.notchState == .collapsed {
                    self.updatePanelKeyboardFocus(allowsFocus: false)
                }
                self.startObservingNotchState()
            }
        }
    }

    private func handlePointerEntered() {
        isPointerInsidePanel = true
        hoverCollapseWorkItem?.cancel()

        guard store.notchState == .collapsed else { return }
        hoverExpandWorkItem?.cancel()

        let work = DispatchWorkItem { [weak self] in
            guard let self, self.isPointerInsidePanel else { return }
            self.store.expandNotch()
            self.syncPanelFrame()
            self.panel.orderFrontRegardless()
        }
        hoverExpandWorkItem = work
        DispatchQueue.main.asyncAfter(deadline: .now() + DesignTokens.notchHoverDelaySeconds, execute: work)
    }

    private func handlePointerExited() {
        isPointerInsidePanel = false
        hoverExpandWorkItem?.cancel()
        hoverCollapseWorkItem?.cancel()

        guard !store.isNotchPinned else { return }
        // 整理小条或搜索框输入时给予稍宽容的移出缓冲，避免手抖误关
        let delay: TimeInterval = (store.isNotchSearchExpanded || store.isNotchQuickTextComposerOpen) ? 0.35 : 0.18
        let work = DispatchWorkItem { [weak self] in
            guard let self, !self.isPointerInsidePanel else { return }
            if case .organizeToast = self.store.notchState {
                // 整理小条若未在编辑也允许温和自动收起
                self.store.collapseNotchIfUnpinned()
            } else {
                self.store.collapseNotchIfUnpinned()
            }
            self.syncPanelFrame()
        }
        hoverCollapseWorkItem = work
        DispatchQueue.main.asyncAfter(deadline: .now() + delay, execute: work)
    }

    private func handleDragEntered() {
        hoverExpandWorkItem?.cancel()
        hoverCollapseWorkItem?.cancel()
        store.enterNotchDropTarget()
        syncPanelFrame()
        panel.orderFrontRegardless()
    }

    private func handleDragExited() {
        store.exitNotchDropTarget()
        syncPanelFrame()
    }

    private func handleDrop(fileURLs: [URL], texts: [String]) -> Bool {
        if !fileURLs.isEmpty {
            let created = store.ingestFiles(fileURLs, fromNotch: true)
            syncPanelFrame()
            return !created.isEmpty
        }
        if let firstText = texts.first {
            let created = store.ingestTextOrURL(firstText, fromNotch: true)
            syncPanelFrame()
            return created != nil
        }
        store.exitNotchDropTarget()
        syncPanelFrame()
        return false
    }

    private func handlePasteFromClipboard() {
        let payload = PasteboardHelper.readGeneralPasteboard()
        store.ingestClipboardContent(
            text: payload.text,
            imageURL: payload.imageURL,
            hasUnsupportedOrEmpty: payload.hasUnsupportedOrEmpty,
            fromNotch: true
        )
        syncPanelFrame()
    }

    private func checkDragProximityToTopEdge() {
        guard store.notchState == .collapsed,
              store.hasActiveLibrary,
              let screen = Self.targetScreen() else {
            return
        }
        let mouse = NSEvent.mouseLocation
        let centerX = screen.frame.midX
        let nearTop = mouse.y >= screen.frame.maxY - 26
        let nearCenter = abs(mouse.x - centerX) <= 180
        if nearTop && nearCenter {
            let pb = NSPasteboard(name: .drag)
            let hasSupportedDrag = pb.types?.contains(where: { [.fileURL, .URL, .string, .tiff, .png].contains($0) }) ?? false
            if hasSupportedDrag {
                store.enterNotchDropTarget()
                syncPanelFrame()
                panel.orderFrontRegardless()
            }
        }
    }

    private func updatePanelKeyboardFocus(allowsFocus: Bool) {
        panel.allowsKeyFocus = allowsFocus
        if allowsFocus {
            NSApp.activate(ignoringOtherApps: true)
            panel.makeKeyAndOrderFront(nil)
        } else if panel.isKeyWindow {
            panel.resignKey()
        }
    }

    private func syncPanelFrame() {
        let screen = Self.targetScreen()
        let frame = Self.targetFrame(for: store.notchState, on: screen)
        if panel.frame != frame {
            panel.setFrame(frame, display: true)
        }
    }

    private static func targetScreen() -> NSScreen? {
        let mouse = NSEvent.mouseLocation
        if let underMouse = NSScreen.screens.first(where: { $0.frame.contains(mouse) }) {
            return underMouse
        }
        return NSScreen.main ?? NSScreen.screens.first
    }

    private static func screenHasPhysicalNotch(_ screen: NSScreen?) -> Bool {
        guard let screen else { return false }
        return screen.safeAreaInsets.top > 0
    }

    private static func targetFrame(for state: NotchPresentationState, on screen: NSScreen?) -> NSRect {
        let screenFrame = screen?.frame ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
        let size: CGSize
        switch state {
        case .collapsed:
            // 收起态严格只占顶部居中迷你热区，绝不遮挡菜单栏左右图标或下方应用点击
            size = DesignTokens.notchCollapsedHotzoneSize
        case .expanded, .dropTarget, .organizeToast:
            size = CGSize(width: DesignTokens.notchCanvasWidth, height: DesignTokens.notchCanvasHeight)
        }
        let originX = round(screenFrame.midX - size.width / 2)
        let originY = round(screenFrame.maxY - size.height)
        return NSRect(x: originX, y: originY, width: size.width, height: size.height)
    }
}
