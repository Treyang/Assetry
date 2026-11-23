import AppKit
import AStudioCore
import SwiftUI

/// 按 `Space` 或双击卡片唤起的极简 Quick Look 悬浮大图预览，再按 `Space` 或 `Esc` 关闭。
struct QuickLookOverlayView: View {
    @Bindable var store: LibraryStore
    let item: AssetItem

    @State private var copied: Bool = false

    private var currentList: [AssetItem] {
        store.filteredItems.isEmpty ? store.items : store.filteredItems
    }

    private var currentIndex: Int? {
        currentList.firstIndex(where: { $0.id == item.id })
    }

    var body: some View {
        ZStack {
            Color.black.opacity(0.62)
                .ignoresSafeArea()
                .onTapGesture {
                    store.quickLookItemID = nil
                }

            VStack(spacing: 0) {
                // 顶部极简标题条
                HStack(spacing: 10) {
                    Image(systemName: item.kind.symbolName)
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(DesignTokens.notchSearchAccent)
                    Text(item.title)
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(.white)
                        .lineLimit(1)
                    Text("\(item.dimensionsText) · \(item.fileSizeText)")
                        .font(.system(size: 11.5, design: .monospaced))
                        .foregroundStyle(.white.opacity(0.6))

                    Spacer()

                    Button {
                        copyContent()
                    } label: {
                        Label(copied ? "已复制" : "复制内容", systemImage: copied ? "checkmark" : "doc.on.doc")
                            .font(.system(size: 11.5, weight: .medium))
                            .foregroundStyle(.white)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 5)
                            .background(
                                copied ? DesignTokens.selectionTeal : Color.white.opacity(0.14),
                                in: Capsule()
                            )
                    }
                    .buttonStyle(.plain)

                    Button {
                        store.quickLookItemID = nil
                    } label: {
                        Image(systemName: "xmark")
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundStyle(.white.opacity(0.85))
                            .frame(width: 28, height: 28)
                            .background(Color.white.opacity(0.14), in: Circle())
                    }
                    .buttonStyle(.plain)
                    .help("关闭预览 (Esc / Space)")
                }
                .padding(.horizontal, 18)
                .padding(.vertical, 12)
                .background(Color(hex: "#111827"))

                // 中央高清晰预览主体
                ZStack {
                    Color(hex: "#0B0F17")
                    AssetThumbnailView(item: item, compact: false)
                        .aspectRatio(item.aspectRatio, contentMode: .fit)
                        .frame(maxWidth: 740, maxHeight: 440)
                        .clipShape(RoundedRectangle(cornerRadius: 10))
                        .padding(20)

                    // 左右切换按钮
                    HStack {
                        if let idx = currentIndex, idx > 0 {
                            navButton(systemName: "chevron.left") {
                                let prev = currentList[idx - 1]
                                store.selectedItemID = prev.id
                                store.quickLookItemID = prev.id
                            }
                        }
                        Spacer()
                        if let idx = currentIndex, idx + 1 < currentList.count {
                            navButton(systemName: "chevron.right") {
                                let next = currentList[idx + 1]
                                store.selectedItemID = next.id
                                store.quickLookItemID = next.id
                            }
                        }
                    }
                    .padding(.horizontal, 14)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)

                // 底部备注与 OCR 摘要条
                if !item.note.isEmpty || item.ocrStatus.extractedText != nil {
                    VStack(alignment: .leading, spacing: 6) {
                        if !item.note.isEmpty {
                            Text(item.note)
                                .font(.system(size: 12.5))
                                .foregroundStyle(.white.opacity(0.9))
                                .lineLimit(3)
                        }
                        if let ocr = item.ocrStatus.extractedText {
                            Text("OCR：\(ocr)")
                                .font(.system(size: 11, design: .monospaced))
                                .foregroundStyle(DesignTokens.notchSearchAccent.opacity(0.9))
                                .lineLimit(2)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 18)
                    .padding(.vertical, 12)
                    .background(Color(hex: "#111827"))
                }
            }
            .frame(maxWidth: 820, maxHeight: 600)
            .clipShape(RoundedRectangle(cornerRadius: 16, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 16, style: .continuous)
                    .stroke(Color.white.opacity(0.14), lineWidth: 1)
            )
            .shadow(color: .black.opacity(0.45), radius: 28, y: 12)
            .padding(32)
        }
        .transition(.opacity)
    }

    private func navButton(systemName: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Image(systemName: systemName)
                .font(.system(size: 15, weight: .semibold))
                .foregroundStyle(.white)
                .frame(width: 34, height: 34)
                .background(Color.black.opacity(0.55), in: Circle())
        }
        .buttonStyle(.plain)
    }

    private func copyContent() {
        let pb = NSPasteboard.general
        pb.clearContents()
        let text = item.note.isEmpty ? (item.ocrStatus.extractedText ?? item.title) : item.note
        pb.setString(text, forType: .string)
        copied = true
        DispatchQueue.main.asyncAfter(deadline: .now() + 1.4) {
            copied = false
        }
    }
}
