import Foundation

/// 灵感资产类型（v0.1 覆盖图片截图、文本片段与网页链接三类高频载体）。
public enum AssetKind: String, CaseIterable, Codable, Sendable, Identifiable {
    case image
    case text
    case link

    public var id: String { rawValue }

    /// 界面展示用中文名称。
    public var displayName: String {
        switch self {
        case .image: return "图片与截图"
        case .text: return "文本 / Prompt"
        case .link: return "网页链接"
        }
    }

    /// 短标签名称，用于刘海整理小条或卡片角标。
    public var shortLabel: String {
        switch self {
        case .image: return "图片"
        case .text: return "文本"
        case .link: return "链接"
        }
    }

    /// 对应的 SF Symbols 图标名。
    public var symbolName: String {
        switch self {
        case .image: return "photo"
        case .text: return "text.quote"
        case .link: return "link"
        }
    }
}

/// 图片类资产在端侧 Apple Vision OCR 的处理状态。
public enum OCRStatus: Equatable, Sendable {
    /// 已识别出可用于搜索与复制的正文文本。
    case ready(String)
    /// 后台识别任务进行中。
    case processing
    /// 已完成扫描，图片为纯视觉构图无有效可读文字。
    case noText
    /// 文本或链接卡片无需走 OCR。
    case notApplicable

    /// 供检索与检查器展示的可读正文；非 `.ready` 时返回 `nil`。
    public var extractedText: String? {
        if case let .ready(text) = self {
            return text
        }
        return nil
    }
}

/// 实体文件在磁盘上的健康状态。
public enum FileHealth: Equatable, Sendable {
    /// 文件存在且可正常读取。
    case healthy
    /// 索引仍在，但用户托管目录里的原文件已被外部移动或删除。
    case missingOriginal(expectedRelativePath: String)

    /// 是否处于原文件缺失异常态。
    public var isMissing: Bool {
        if case .missingOriginal = self {
            return true
        }
        return false
    }
}

/// UI 先行原型期内置的 8 种精选参考图渲染样式，让瀑布流在接入真实磁盘图前也具备高完成度视觉质感。
public enum MockVisualStyle: String, Codable, Sendable {
    case editorialPoster
    case uiWireframe
    case warmPhotography
    case architectureDiagram
    case codeSnippetShot
    case typographicQuote
    case dataChart
    case darkNotchMock
}

/// 资产库中的单条灵感资产实体。
public struct AssetItem: Identifiable, Equatable, Sendable {
    public let id: UUID
    public var title: String
    public var kind: AssetKind
    public var note: String
    public var tags: [String]
    public var sourceURL: String?
    public var ocrStatus: OCRStatus
    public var fileHealth: FileHealth
    /// 卡片预览区宽高比（宽 / 高），驱动瀑布流自然错落排布。
    public var aspectRatio: Double
    public var dimensionsText: String
    public var fileSizeText: String
    /// 若为用户从本机实际拖入/粘贴的文件，保存其文件 URL 以渲染真实图片或向外拖出。
    public var localFileURL: URL?
    public var mockVisualStyle: MockVisualStyle
    public var accentHex: String
    public let createdAt: Date
    public var updatedAt: Date

    public init(
        id: UUID = UUID(),
        title: String,
        kind: AssetKind,
        note: String = "",
        tags: [String] = [],
        sourceURL: String? = nil,
        ocrStatus: OCRStatus = .notApplicable,
        fileHealth: FileHealth = .healthy,
        aspectRatio: Double = 1.25,
        dimensionsText: String = "—",
        fileSizeText: String = "—",
        localFileURL: URL? = nil,
        mockVisualStyle: MockVisualStyle = .editorialPoster,
        accentHex: String = "#0D9384",
        createdAt: Date = Date(),
        updatedAt: Date = Date()
    ) {
        self.id = id
        self.title = title
        self.kind = kind
        self.note = note
        self.tags = tags
        self.sourceURL = sourceURL
        self.ocrStatus = ocrStatus
        self.fileHealth = fileHealth
        self.aspectRatio = aspectRatio
        self.dimensionsText = dimensionsText
        self.fileSizeText = fileSizeText
        self.localFileURL = localFileURL
        self.mockVisualStyle = mockVisualStyle
        self.accentHex = accentHex
        self.createdAt = createdAt
        self.updatedAt = updatedAt
    }

    /// 判断是否尚未归类任何标签。
    public var isUntagged: Bool {
        tags.isEmpty
    }
}

/// 主窗口左侧边栏的固定与动态筛选条件。
public enum SidebarFilter: Equatable, Hashable, Sendable {
    case all
    case untagged
    case kind(AssetKind)
    case tag(String)
}

/// 顶部刘海悬浮面板的状态机（对齐 Refto 实测形态流转）。
public enum NotchPresentationState: Equatable, Sendable {
    /// 收起为顶部贴边药丸（无刘海屏 `60 × 5 pt`）或隐身贴合物理刘海。
    case collapsed
    /// 悬停或快捷键唤起后的标准展开操作盘（`680 × 252 pt`）。
    case expanded
    /// 拖拽内容靠近屏幕顶边时切出的虚线收集目标框。
    case dropTarget
    /// 成功收容后切出的紧致灵动岛整理小条，支持即刻打标、写备注、直达打开或撤回。
    case organizeToast(itemID: UUID)
}

/// 原型阶段专用的异常边界演练开关，便于在不破坏本机文件夹的前提下逐项点验兜底交互。
public enum PrototypeAnomalyMode: String, CaseIterable, Identifiable, Sendable {
    case none
    case emptyLibrary
    case disconnectedLibrary
    case permissionDenied
    case missingFiles
    case ocrProcessing

    public var id: String { rawValue }

    /// 侧边栏下拉/选择器显示名。
    public var displayName: String {
        switch self {
        case .none: return "正常状态"
        case .emptyLibrary: return "空库空态"
        case .disconnectedLibrary: return "外接盘失联"
        case .permissionDenied: return "目录只读拒写"
        case .missingFiles: return "原文件缺失"
        case .ocrProcessing: return "OCR 识别中"
        }
    }

    /// 简短状态说明。
    public var summary: String {
        switch self {
        case .none: return "展示完整灵感流与常规操作"
        case .emptyLibrary: return "模拟新库 0 条资产时的空白引导"
        case .disconnectedLibrary: return "模拟外接盘拔掉导致库路径失联"
        case .permissionDenied: return "模拟选中无写入权限的只读目录"
        case .missingFiles: return "模拟 Finder 删掉原图后的容灾占位"
        case .ocrProcessing: return "模拟刚入库截图仍在后台识图"
        }
    }
}
