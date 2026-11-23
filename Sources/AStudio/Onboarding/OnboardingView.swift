import AppKit
import AStudioCore
import SwiftUI

/// 首次启动与切换库的路径引导界面：确保所有文件严格落在用户选定的单个文件夹下。
struct OnboardingView: View {
    @Bindable var store: LibraryStore
    let onChooseFolder: () -> Void
    let onOpenMainWindow: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 20) {
            headerSection

            if let errorMessage = store.onboardingErrorMessage {
                errorBanner(errorMessage)
            }

            if let nonEmptyURL = store.pendingNonEmptyConfirmationURL {
                nonEmptyConfirmationCard(url: nonEmptyURL, itemCount: store.pendingNonEmptyItemCount)
            } else {
                mainActionsSection
            }

            if !store.recentLocations.isEmpty {
                recentLibrariesSection
            }

            footerNotice
        }
        .padding(.horizontal, 28)
        .padding(.bottom, 26)
        .padding(.top, 36)
        .frame(width: 560)
        .background(Color.white)
        .preferredColorScheme(.light)
    }

    private var headerSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 10) {
                RoundedRectangle(cornerRadius: 10)
                    .fill(Color.black)
                    .frame(width: 36, height: 36)
                    .overlay(
                        Image(systemName: "rectangle.topthird.inset.filled")
                            .font(.system(size: 16, weight: .semibold))
                            .foregroundStyle(Color(hex: "#2BB3A3"))
                    )
                VStack(alignment: .leading, spacing: 2) {
                    Text("欢迎使用 astudio")
                        .font(.system(size: 19, weight: .bold))
                        .foregroundStyle(DesignTokens.primaryText)
                    Text("轻盈本地灵感库 · 顶部刘海秒收秒取")
                        .font(.system(size: 12.5))
                        .foregroundStyle(DesignTokens.subtleText)
                }
                Spacer()
                if store.hasActiveLibrary {
                    Button("返回主窗") {
                        store.showOnboardingWindow = false
                        onOpenMainWindow()
                    }
                    .buttonStyle(.bordered)
                }
            }

            Text("你的所有原图与 astudio.sqlite 索引库都只会放进你亲手选定的这一个文件夹里，不藏进系统隐蔽目录，拷走整个文件夹就能搬家。")
                .font(.system(size: 13))
                .foregroundStyle(Color(hex: "#374151"))
                .lineSpacing(3)
                .padding(.top, 4)
        }
    }

    private func errorBanner(_ message: String) -> some View {
        HStack(alignment: .top, spacing: 10) {
            Image(systemName: "exclamationmark.triangle.fill")
                .foregroundStyle(Color(hex: "#DC2626"))
                .padding(.top, 2)
            VStack(alignment: .leading, spacing: 4) {
                Text("当前目录暂不可用")
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(Color(hex: "#991B1B"))
                Text(message)
                    .font(.system(size: 12))
                    .foregroundStyle(Color(hex: "#B91C1C"))
                    .fixedSize(horizontal: false, vertical: true)
            }
            Spacer()
        }
        .padding(12)
        .background(Color(hex: "#FEF2F2"), in: RoundedRectangle(cornerRadius: 10))
        .overlay(
            RoundedRectangle(cornerRadius: 10)
                .stroke(Color(hex: "#FECACA"), lineWidth: 1)
        )
    }

    private func nonEmptyConfirmationCard(url: URL, itemCount: Int) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(spacing: 8) {
                Image(systemName: "folder.badge.questionmark")
                    .font(.system(size: 16, weight: .semibold))
                    .foregroundStyle(Color(hex: "#D97706"))
                Text("这个文件夹里已有 \(itemCount) 项其他文件")
                    .font(.system(size: 14, weight: .semibold))
                    .foregroundStyle(DesignTokens.primaryText)
            }

            Text("「\(url.path)」不是空的（也不含已有 astudio 库）。为防和原有文件混在一块，建议在它里面新建一个专门的子目录 astudio-library。")
                .font(.system(size: 12.5))
                .foregroundStyle(Color(hex: "#4B5563"))
                .lineSpacing(2)

            HStack(spacing: 10) {
                Button {
                    if store.createRecommendedSubfolderAndBind(under: url) {
                        onOpenMainWindow()
                    }
                } label: {
                    Label("新建 astudio-library 并挂载（推荐）", systemImage: "folder.badge.plus")
                        .frame(maxWidth: .infinity)
                }
                .buttonStyle(.borderedProminent)
                .tint(DesignTokens.selectionTeal)

                Button("仍直接使用此目录") {
                    if store.selectDirectory(at: url, allowNonEmptyDirectly: true) {
                        onOpenMainWindow()
                    }
                }
                .buttonStyle(.bordered)

                Button("重新选") {
                    store.cancelPendingNonEmptyConfirmation()
                    onChooseFolder()
                }
                .buttonStyle(.plain)
                .foregroundStyle(DesignTokens.subtleText)
            }
        }
        .padding(14)
        .background(Color(hex: "#FFFBEB"), in: RoundedRectangle(cornerRadius: 12))
        .overlay(
            RoundedRectangle(cornerRadius: 12)
                .stroke(Color(hex: "#FDE68A"), lineWidth: 1)
        )
    }

    private var mainActionsSection: some View {
        VStack(spacing: 12) {
            Button(action: onChooseFolder) {
                HStack(spacing: 14) {
                    RoundedRectangle(cornerRadius: 9)
                        .fill(DesignTokens.selectionTeal.opacity(0.14))
                        .frame(width: 42, height: 42)
                        .overlay(
                            Image(systemName: "folder.badge.gearshape")
                                .font(.system(size: 18, weight: .semibold))
                                .foregroundStyle(DesignTokens.selectionTeal)
                        )
                    VStack(alignment: .leading, spacing: 3) {
                        Text("选择本地文件夹作为资产库")
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(DesignTokens.primaryText)
                        Text("可选全新空文件夹，或直接打开已迁移过来的旧库目录")
                            .font(.system(size: 12))
                            .foregroundStyle(DesignTokens.subtleText)
                    }
                    Spacer()
                    Image(systemName: "chevron.right")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(DesignTokens.subtleText)
                }
                .padding(14)
                .background(DesignTokens.sidebarSurface, in: RoundedRectangle(cornerRadius: 12))
                .overlay(
                    RoundedRectangle(cornerRadius: 12)
                        .stroke(DesignTokens.selectionTeal.opacity(0.35), lineWidth: 1.5)
                )
            }
            .buttonStyle(.plain)

            Button {
                store.openDemoLibrary()
                onOpenMainWindow()
            } label: {
                HStack(spacing: 14) {
                    RoundedRectangle(cornerRadius: 9)
                        .fill(Color.black.opacity(0.06))
                        .frame(width: 42, height: 42)
                        .overlay(
                            Image(systemName: "sparkles")
                                .font(.system(size: 17, weight: .medium))
                                .foregroundStyle(DesignTokens.primaryText)
                        )
                    VStack(alignment: .leading, spacing: 3) {
                        Text("先逛逛内置示例体验库")
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(DesignTokens.primaryText)
                        Text("无需建目录，立即载入 10 条图文/Prompt 原型灵感体验刘海与瀑布流")
                            .font(.system(size: 12))
                            .foregroundStyle(DesignTokens.subtleText)
                    }
                    Spacer()
                    Image(systemName: "arrow.right")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(DesignTokens.subtleText)
                }
                .padding(14)
                .background(Color.white, in: RoundedRectangle(cornerRadius: 12))
                .overlay(
                    RoundedRectangle(cornerRadius: 12)
                        .stroke(Color(hex: "#E5E7EB"), lineWidth: 1)
                )
            }
            .buttonStyle(.plain)
        }
    }

    private var recentLibrariesSection: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text("最近切换过的目录")
                .font(.system(size: 11.5, weight: .semibold))
                .foregroundStyle(DesignTokens.subtleText)
            ForEach(store.recentLocations, id: \.self) { location in
                Button {
                    if store.selectDirectory(at: location.rootURL) {
                        onOpenMainWindow()
                    }
                } label: {
                    HStack(spacing: 8) {
                        Image(systemName: "clock.arrow.circlepath")
                            .font(.system(size: 12))
                            .foregroundStyle(DesignTokens.selectionTeal)
                        Text(location.displayName)
                            .font(.system(size: 12.5, weight: .medium))
                            .foregroundStyle(DesignTokens.primaryText)
                        Text(location.rootURL.path)
                            .font(.system(size: 11))
                            .foregroundStyle(DesignTokens.subtleText)
                            .lineLimit(1)
                            .truncationMode(.middle)
                        Spacer()
                    }
                    .padding(.vertical, 6)
                    .padding(.horizontal, 10)
                    .background(DesignTokens.sidebarSurface, in: RoundedRectangle(cornerRadius: 8))
                }
                .buttonStyle(.plain)
            }
        }
    }

    private var footerNotice: some View {
        HStack(spacing: 6) {
            Image(systemName: "lock.shield")
                .font(.system(size: 11))
            Text("v0.1 UI 原型期：当前尚未写入 SQLite，后续确认信息卡片后再落盘真实数据库与 Vision OCR。")
                .font(.system(size: 11.5))
        }
        .foregroundStyle(DesignTokens.subtleText)
    }
}
