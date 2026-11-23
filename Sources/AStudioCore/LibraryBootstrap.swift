import Foundation

/// 描述用户指定的独立资源库目录布局，确保数据与程序安装路径完全解耦。
public struct LibraryLocation: Equatable, Hashable, Sendable {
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

    /// 目录展示名称（取末级文件夹名）。
    public var displayName: String {
        let name = rootURL.lastPathComponent
        return name.isEmpty ? rootURL.path : name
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

/// 校验用户所选文件夹或已挂载库目录后的状态分类。
public enum LibraryDirectoryStatus: Equatable, Sendable {
    /// 已有完整或半完整的 astudio 库结构（含 `astudio.sqlite` 或 `files/` 目录），且具备读写权限。
    case existingLibrary(LibraryLocation)
    /// 全新空目录（忽略系统生成的 `.DS_Store`），具备读写权限，可直接建库。
    case emptyDirectory(LibraryLocation)
    /// 已有其他非 astudio 文件的非空目录，需要向用户二次确认是否创建子目录。
    case nonEmptyNonLibrary(LibraryLocation, itemCount: Int)
    /// 目录存在但不可读或只读不可写。
    case unreadableOrUnwritable(URL)
    /// 路径不存在（常见于外接硬盘拔掉、目录被重命名或移除）。
    case missing(URL)
    /// 指向的是普通文件而非文件夹。
    case notADirectory(URL)
}

/// 负责校验用户指定资产库文件夹的合法性、读写权限与推荐子目录生成。
public enum LibraryDirectoryValidator {
    /// 推荐新建子目录名称，用于避免混杂用户已有文件夹内容。
    public static let recommendedSubfolderName = "astudio-library"

    /// 校验目标 URL 是否适合作为 astudio 自包含资源库根目录。
    public static func validate(url: URL, fileManager: FileManager = .default) -> LibraryDirectoryStatus {
        let standardized = URL(fileURLWithPath: url.standardizedFileURL.path, isDirectory: true)
        var isDirectory: ObjCBool = false

        guard fileManager.fileExists(atPath: standardized.path, isDirectory: &isDirectory) else {
            return .missing(standardized)
        }

        guard isDirectory.boolValue else {
            return .notADirectory(standardized)
        }

        guard fileManager.isReadableFile(atPath: standardized.path),
              fileManager.isWritableFile(atPath: standardized.path) else {
            return .unreadableOrUnwritable(standardized)
        }

        let entries: [URL]
        do {
            entries = try fileManager.contentsOfDirectory(
                at: standardized,
                includingPropertiesForKeys: [.isDirectoryKey],
                options: []
            )
        } catch {
            return .unreadableOrUnwritable(standardized)
        }

        let effectiveEntries = entries.filter { $0.lastPathComponent != ".DS_Store" }
        let location = LibraryLocation(rootURL: standardized)

        let hasDatabase = effectiveEntries.contains { $0.lastPathComponent == "astudio.sqlite" }
        let hasFilesDirectory = effectiveEntries.contains { entry in
            guard entry.lastPathComponent == "files" else { return false }
            let values = try? entry.resourceValues(forKeys: [.isDirectoryKey])
            return values?.isDirectory == true
        }

        if hasDatabase || hasFilesDirectory {
            return .existingLibrary(location)
        }

        if effectiveEntries.isEmpty {
            return .emptyDirectory(location)
        }

        return .nonEmptyNonLibrary(location, itemCount: effectiveEntries.count)
    }

    /// 当用户误选非空目录时，返回推荐的隔离新建子目录路径（`<父目录>/astudio-library`）。
    public static func recommendedSubfolderURL(under parentURL: URL) -> URL {
        let standardized = URL(fileURLWithPath: parentURL.standardizedFileURL.path, isDirectory: true)
        return standardized.appendingPathComponent(recommendedSubfolderName, isDirectory: true)
    }

    /// 在已授权的库根目录创建标准目录结构（仅当用户明确确认创建子目录或初始化库时调用）。
    public static func prepareLibraryStructure(at location: LibraryLocation, fileManager: FileManager = .default) throws {
        try fileManager.createDirectory(at: location.rootURL, withIntermediateDirectories: true)
        try fileManager.createDirectory(at: location.filesDirectoryURL, withIntermediateDirectories: true)
    }
}
