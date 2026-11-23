import AppKit
import AStudioCore
import SwiftUI

/// 主窗口右侧悬浮轻检查器（对齐 Refto 悬浮卡片风格：底色 `#F7F7F7`、边框 `#F0F0F0`）。
struct InspectorView: View {
    @Bindable var store: LibraryStore
    let onOpenQuickLook: (UUID) -> Void
    let onRelinkMissingFile: (UUID) -> Void

    @State private var titleDraft: String = ""
    @State private var noteDraft: String = ""
    @State private var sourceURLDraft: String = ""
    @State private var newTagDraft: String = ""
    @State private var copiedField: String?

    var body: some View {
        Group {
            if let item = store.selectedItem {
                ScrollView(.vertical, showsIndicators: true) {
                    VStack(alignment: .leading, spacing: 14) {
                        previewSection(item)
                        titleSection(item)
                        noteSection(item)
                        tagsSection(item)
                        sourceURLSection(item)

                        if item.kind == .image {
                            ocrSection(item)
                        }

                        metadataSection(item)
                        actionsSection(item)
                    }
                    .padding(14)
                }
                .onAppear {
                    syncDrafts(from: item)
                }
                .onChange(of: item.id) { _, _ in
                    syncDrafts(from: item)
                }
                .onChange(of: item.note) { _, newValue in
                    if newValue != noteDraft {
                        noteDraft = newValue
                    }
                }
            } else {
                emptyInspectorView
            }
        }
        .frame(width: DesignTokens.inspectorWidth)
        .frame(maxHeight: .infinity)
        .background(DesignTokens.sidebarSurface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .stroke(DesignTokens.inspectorBorder, lineWidth: 1)
        )
        .padding(.top, 8)
        .padding(.bottom, 10)
        .padding(.trailing, 10)
    }

    // MARK: - 各区块

    private func previewSection(_ item: AssetItem) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            ZStack(alignment: .bottomTrailing) {
                AssetThumbnailView(item: item, compact: false)
                    .frame(height: 156)
                    .frame(maxWidth: .infinity)
                    .clipShape(RoundedRectangle(cornerRadius: 9, style: .continuous))
                    .overlay(
                        RoundedRectangle(cornerRadius: 9, style: .continuous)
                            .stroke(Color.black.opacity(0.06), lineWidth: 1)
                    )
                    .contentShape(RoundedRectangle(cornerRadius: 9, style: .continuous))
                    .onTapGesture {
                        onOpenQuickLook(item.id)
                    }

                Button {
                    onOpenQuickLook(item.id)
                } label: {
                    Label("预览", systemImage: "arrow.up.left.and.arrow.down.right")
                        .font(.system(size: 10.5, weight: .medium))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 4)
                        .background(Color.black.opacity(0.65), in: Capsule())
                }
                .buttonStyle(.plain)
                .padding(8)
            }

            if case let .missingOriginal(expectedPath) = item.fileHealth {
                VStack(alignment: .leading, spacing: 6) {
                    HStack(spacing: 6) {
                        Image(systemName: "exclamationmark.triangle.fill")
                            .font(.system(size: 11.5))
                            .foregroundStyle(Color(hex: "#DC2626"))
                        Text("原文件已缺失")
                            .font(.system(size: 11.5, weight: .semibold))
                            .foregroundStyle(Color(hex: "#991B1B"))
                    }
                    Text("原路径：\(expectedPath)。备注与 OCR 文字均已安全保留。")
                        .font(.system(size: 11))
                        .foregroundStyle(Color(hex: "#B91C1C"))
                        .fixedSize(horizontal: false, vertical: true)
                    Button {
                        onRelinkMissingFile(item.id)
                    } label: {
                        Label("重新定位原文件", systemImage: "link.badge.plus")
                            .frame(maxWidth: .infinity)
                    }
                    .buttonStyle(.borderedProminent)
                    .tint(Color(hex: "#DC2626"))
                    .controlSize(.small)
                }
                .padding(10)
                .background(Color(hex: "#FEF2F2"), in: RoundedRectangle(cornerRadius: 9))
                .overlay(
                    RoundedRectangle(cornerRadius: 9)
                        .stroke(Color(hex: "#FECACA"), lineWidth: 1)
                )
            }
        }
    }

    private func titleSection(_ item: AssetItem) -> some View {
        VStack(alignment: .leading, spacing: 5) {
            sectionHeader("标题")
            TextField("输入素材标题", text: $titleDraft)
                .textFieldStyle(.plain)
                .font(.system(size: 13, weight: .semibold))
                .foregroundStyle(DesignTokens.primaryText)
                .padding(.horizontal, 9)
                .padding(.vertical, 7)
                .background(Color.white, in: RoundedRectangle(cornerRadius: 8))
                .overlay(
                    RoundedRectangle(cornerRadius: 8)
                        .stroke(Color(hex: "#E5E7EB"), lineWidth: 1)
                )
                .onChange(of: titleDraft) { _, newValue in
                    store.updateTitle(for: item.id, title: newValue)
                }
        }
    }

    private func noteSection(_ item: AssetItem) -> some View {
        VStack(alignment: .leading, spacing: 5) {
            HStack {
                sectionHeader("备注 / Prompt")
                Spacer()
                copyButton(fieldKey: "note", textToCopy: noteDraft, label: "复制")
            }

            TextEditor(text: $noteDraft)
                .font(.system(size: 12))
                .foregroundStyle(DesignTokens.primaryText)
                .scrollContentBackground(.hidden)
                .padding(6)
                .frame(minHeight: 84, maxHeight: 132)
                .background(Color.white, in: RoundedRectangle(cornerRadius: 8))
                .overlay(
                    RoundedRectangle(cornerRadius: 8)
                        .stroke(Color(hex: "#E5E7EB"), lineWidth: 1)
                )
                .onChange(of: noteDraft) { _, newValue in
                    store.updateNote(for: item.id, note: newValue)
                }
        }
    }

    private func tagsSection(_ item: AssetItem) -> some View {
        VStack(alignment: .leading, spacing: 7) {
            sectionHeader("标签")

            if !item.tags.isEmpty {
                InspectorTagWrapView(tags: item.tags) { tag in
                    store.removeTag(tag, from: item.id)
                }
            }

            HStack(spacing: 6) {
                TextField("添加标签后回车…", text: $newTagDraft)
                    .textFieldStyle(.plain)
                    .font(.system(size: 12))
                    .foregroundStyle(DesignTokens.primaryText)
                    .padding(.horizontal, 9)
                    .padding(.vertical, 6)
                    .background(Color.white, in: RoundedRectangle(cornerRadius: 7))
                    .overlay(
                        RoundedRectangle(cornerRadius: 7)
                            .stroke(Color(hex: "#E5E7EB"), lineWidth: 1)
                    )
                    .onSubmit {
                        commitNewTag(to: item.id)
                    }

                Button("添加") {
                    commitNewTag(to: item.id)
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .disabled(newTagDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
        }
    }

    private func sourceURLSection(_ item: AssetItem) -> some View {
        VStack(alignment: .leading, spacing: 5) {
            HStack {
                sectionHeader("来源链接")
                Spacer()
                if let urlStr = item.sourceURL, !urlStr.isEmpty {
                    copyButton(fieldKey: "url", textToCopy: urlStr, label: "复制")
                    if let url = URL(string: urlStr), url.scheme?.hasPrefix("http") == true {
                        Button {
                            NSWorkspace.shared.open(url)
                        } label: {
                            Image(systemName: "arrow.up.right.square")
                                .font(.system(size: 11))
                                .foregroundStyle(DesignTokens.selectionTeal)
                        }
                        .buttonStyle(.plain)
                        .help("在浏览器打开")
                    }
                }
            }

            TextField("可选，贴入来源网址…", text: $sourceURLDraft)
                .textFieldStyle(.plain)
                .font(.system(size: 11.5, design: .monospaced))
                .foregroundStyle(DesignTokens.primaryText)
                .padding(.horizontal, 9)
                .padding(.vertical, 6)
                .background(Color.white, in: RoundedRectangle(cornerRadius: 8))
                .overlay(
                    RoundedRectangle(cornerRadius: 8)
                        .stroke(Color(hex: "#E5E7EB"), lineWidth: 1)
                )
                .onChange(of: sourceURLDraft) { _, newValue in
                    store.updateSourceURL(for: item.id, sourceURL: newValue)
                }
        }
    }

    private func ocrSection(_ item: AssetItem) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                sectionHeader("识别文字（Apple Vision OCR）")
                Spacer()
                if let ocrText = item.ocrStatus.extractedText {
                    copyButton(fieldKey: "ocr", textToCopy: ocrText, label: "复制 OCR")
                }
            }

            switch item.ocrStatus {
            case let .ready(text):
                Text(text)
                    .font(.system(size: 11.5))
                    .foregroundStyle(Color(hex: "#374151"))
                    .lineSpacing(2.5)
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(9)
                    .background(Color.white, in: RoundedRectangle(cornerRadius: 8))
                    .overlay(
                        RoundedRectangle(cornerRadius: 8)
                            .stroke(Color(hex: "#E5E7EB"), lineWidth: 1)
                    )

            case .processing:
                HStack(spacing: 8) {
                    ProgressView()
                        .controlSize(.small)
                    Text("后台识别图中文字中，完成后自动可搜…")
                        .font(.system(size: 11.5))
                        .foregroundStyle(DesignTokens.subtleText)
                }
                .padding(10)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(Color.white, in: RoundedRectangle(cornerRadius: 8))
                .overlay(
                    RoundedRectangle(cornerRadius: 8)
                        .stroke(Color(hex: "#E5E7EB"), lineWidth: 1)
                )

            case .noText:
                Text("已完成扫描：这是一张纯视觉构图，未检测到可读文字。")
                    .font(.system(size: 11.5))
                    .foregroundStyle(DesignTokens.subtleText)
                    .padding(9)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(Color.white.opacity(0.7), in: RoundedRectangle(cornerRadius: 8))

            case .notApplicable:
                EmptyView()
            }
        }
    }

    private func metadataSection(_ item: AssetItem) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            sectionHeader("元信息")
            VStack(spacing: 5) {
                metaRow("类型", item.kind.displayName)
                metaRow("规格", item.dimensionsText)
                metaRow("大小", item.fileSizeText)
                metaRow("收容时间", Self.dateFormatter.string(from: item.createdAt))
            }
            .padding(10)
            .background(Color.white, in: RoundedRectangle(cornerRadius: 8))
            .overlay(
                RoundedRectangle(cornerRadius: 8)
                    .stroke(Color(hex: "#E5E7EB"), lineWidth: 1)
            )
        }
    }

    private func actionsSection(_ item: AssetItem) -> some View {
        HStack(spacing: 8) {
            if let localURL = item.localFileURL, FileManager.default.fileExists(atPath: localURL.path) {
                Button {
                    NSWorkspace.shared.activateFileViewerSelecting([localURL])
                } label: {
                    Label("在 Finder 中定位", systemImage: "folder")
                        .frame(maxWidth: .infinity)
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
            }

            Button(role: .destructive) {
                store.deleteItem(item.id)
            } label: {
                Label("移除条目", systemImage: "trash")
                    .frame(maxWidth: .infinity)
            }
            .buttonStyle(.bordered)
            .controlSize(.small)
        }
        .padding(.top, 4)
    }

    private var emptyInspectorView: some View {
        VStack(spacing: 10) {
            Image(systemName: "sidebar.right")
                .font(.system(size: 26, weight: .light))
                .foregroundStyle(Color(hex: "#9CA3AF"))
            Text("选中任意素材")
                .font(.system(size: 13.5, weight: .semibold))
                .foregroundStyle(DesignTokens.primaryText)
            Text("在这里查看与编辑标题、备注、标签和图中识别文字。")
                .font(.system(size: 11.5))
                .foregroundStyle(DesignTokens.subtleText)
                .multilineTextAlignment(.center)
                .padding(.horizontal, 20)
        }
    }

    // MARK: - 辅助组件

    private func sectionHeader(_ text: String) -> some View {
        Text(text)
            .font(.system(size: 11, weight: .semibold))
            .foregroundStyle(DesignTokens.subtleText)
    }

    private func metaRow(_ label: String, _ value: String) -> some View {
        HStack {
            Text(label)
                .font(.system(size: 11))
                .foregroundStyle(DesignTokens.subtleText)
            Spacer()
            Text(value)
                .font(.system(size: 11, weight: .medium, design: .monospaced))
                .foregroundStyle(DesignTokens.primaryText)
        }
    }

    private func copyButton(fieldKey: String, textToCopy: String, label: String) -> some View {
        let isCopied = copiedField == fieldKey
        return Button {
            guard !textToCopy.isEmpty else { return }
            let pb = NSPasteboard.general
            pb.clearContents()
            pb.setString(textToCopy, forType: .string)
            copiedField = fieldKey
            store.mainBannerToast = "已复制到剪贴板"
            DispatchQueue.main.asyncAfter(deadline: .now() + 1.4) {
                if copiedField == fieldKey {
                    copiedField = nil
                }
            }
        } label: {
            HStack(spacing: 3) {
                Image(systemName: isCopied ? "checkmark" : "doc.on.doc")
                    .font(.system(size: 10))
                Text(isCopied ? "已复制" : label)
                    .font(.system(size: 10.5, weight: .medium))
            }
            .foregroundStyle(isCopied ? DesignTokens.selectionTeal : DesignTokens.subtleText)
        }
        .buttonStyle(.plain)
        .disabled(textToCopy.isEmpty)
    }

    private func syncDrafts(from item: AssetItem) {
        titleDraft = item.title
        noteDraft = item.note
        sourceURLDraft = item.sourceURL ?? ""
        newTagDraft = ""
    }

    private func commitNewTag(to itemID: UUID) {
        let clean = newTagDraft.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !clean.isEmpty else { return }
        store.addTag(clean, to: itemID)
        newTagDraft = ""
    }

    private static let dateFormatter: DateFormatter = {
        let formatter = DateFormatter()
        formatter.dateFormat = "MM-dd HH:mm"
        return formatter
    }()
}

/// 轻检查器里的标签自动换行胶囊流布局。
private struct InspectorTagWrapView: View {
    let tags: [String]
    let onRemove: (String) -> Void

    var body: some View {
        FlowTagsLayout(spacing: 6) {
            ForEach(tags, id: \.self) { tag in
                HStack(spacing: 4) {
                    Text("#\(tag)")
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(DesignTokens.selectionTeal)
                    Button {
                        onRemove(tag)
                    } label: {
                        Image(systemName: "xmark")
                            .font(.system(size: 8.5, weight: .bold))
                            .foregroundStyle(DesignTokens.selectionTeal.opacity(0.75))
                    }
                    .buttonStyle(.plain)
                }
                .padding(.horizontal, 8)
                .padding(.vertical, 4)
                .background(DesignTokens.selectionTeal.opacity(0.11), in: Capsule())
            }
        }
    }
}

/// SwiftUI 原生 `Layout` 协议实现的自适应换行流布局，零外部依赖。
private struct FlowTagsLayout: Layout {
    var spacing: CGFloat = 6

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let maxWidth = proposal.width ?? 260
        var x: CGFloat = 0
        var y: CGFloat = 0
        var lineHeight: CGFloat = 0

        for subview in subviews {
            let size = subview.sizeThatFits(.unspecified)
            if x + size.width > maxWidth, x > 0 {
                x = 0
                y += lineHeight + spacing
                lineHeight = 0
            }
            x += size.width + spacing
            lineHeight = max(lineHeight, size.height)
        }
        return CGSize(width: maxWidth, height: y + lineHeight)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        var x = bounds.minX
        var y = bounds.minY
        var lineHeight: CGFloat = 0

        for subview in subviews {
            let size = subview.sizeThatFits(.unspecified)
            if x + size.width > bounds.maxX, x > bounds.minX {
                x = bounds.minX
                y += lineHeight + spacing
                lineHeight = 0
            }
            subview.place(at: CGPoint(x: x, y: y), proposal: ProposedViewSize(size))
            x += size.width + spacing
            lineHeight = max(lineHeight, size.height)
        }
    }
}
