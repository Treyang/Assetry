import AStudioCore
import Foundation
import Testing

/// 验证独立存储路径模型不会将索引库写死到外部绝对路径，全部派生于用户指定根目录。
@Test("资源库目录派生位置保持自包含")
func libraryLocationStaysSelfContained() {
    let customRoot = URL(fileURLWithPath: "/tmp/astudio-sample-library")
    let location = LibraryLocation(rootURL: customRoot)

    #expect(location.databaseURL.path == "/tmp/astudio-sample-library/astudio.sqlite")
    #expect(location.filesDirectoryURL.path == "/tmp/astudio-sample-library/files")
    #expect(location.databaseURL.deletingLastPathComponent() == location.rootURL)
}

/// 验证无论调用方是否带尾斜杠，标准化后的目录地址保持一致。
@Test("目录路径初始化兼容带斜杠与不带斜杠输入")
func libraryLocationNormalizesTrailingSlash() {
    let plain = LibraryLocation(rootURL: URL(fileURLWithPath: "/tmp/astudio-a"))
    let dir = LibraryLocation(rootURL: URL(fileURLWithPath: "/tmp/astudio-a/", isDirectory: true))

    #expect(plain == dir)
    #expect(plain.rootURL.hasDirectoryPath)
}
