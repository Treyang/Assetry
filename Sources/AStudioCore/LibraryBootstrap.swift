import Foundation

/// 描述用户指定的独立资源库目录布局，确保数据与程序安装路径完全解耦。
public struct LibraryLocation: Equatable, Sendable {
    /// 资源库根目录路径（由用户首次启动指定，整个目录可整体迁移）。
    public let rootURL: URL

    /// 本地 SQLite 元数据与全文索引文件路径。
    public var databaseURL: URL {
        rootURL.appendingPathComponent("astudio.sqlite", isDirectory: false)
    }

    /// 托管资产原文件存放目录（按年月归档或扁平映射，具体规范待 UI 先行后确认）。
    public var filesDirectoryURL: URL {
        rootURL.appendingPathComponent("files", isDirectory: true)
    }

    /// 初始化资源库路径描述；统一标准化为目录型文件 URL，保证尾斜杠与父目录比较语义一致。
    public init(rootURL: URL) {
        self.rootURL = URL(fileURLWithPath: rootURL.standardizedFileURL.path, isDirectory: true)
    }
}

/// 项目基础启动元数据，供初始化构建与健康检查校验。
public enum AStudioMetadata {
    public static let appName = "astudio"
    public static let version = "0.1.0-alpha"
}
