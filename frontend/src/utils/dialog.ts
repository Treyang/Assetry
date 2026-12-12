import { nextTick, onBeforeUnmount, ref, watch, type Ref } from 'vue'

/** 原生弹层生命周期、关闭后焦点归还与 WebKit 点击坐标轻关闭兜底。 */
export function useNativeDialog(open: Ref<boolean> | (() => boolean)) {
  const dialogRef = ref<HTMLDialogElement | null>(null)
  const readOpen = () => typeof open === 'function' ? open() : open.value
  let outside: HTMLDialogElement | null = null
  let previouslyFocused: HTMLElement | null = null

  function restoreFocus() {
    const target = previouslyFocused
    previouslyFocused = null
    if (target && target.isConnected && !target.hasAttribute('disabled')) {
      window.requestAnimationFrame(() => {
        if (target.isConnected) target.focus({ preventScroll: true })
      })
    }
  }

  function onNativeClose() {
    restoreFocus()
  }

  watch(dialogRef, (dialog, prev) => {
    prev?.removeEventListener('close', onNativeClose)
    dialog?.addEventListener('close', onNativeClose)
  })

  const sync = async () => {
    await nextTick()
    const dialog = dialogRef.value
    if (!dialog) return
    if (readOpen() && !dialog.open) {
      previouslyFocused = document.activeElement instanceof HTMLElement ? document.activeElement : null
      dialog.showModal()
      // 若弹窗内未声明 autofocus，优先让 dialog 自身接管初始焦点，避免打开瞬间给首项导航钮套上刺眼焦点环。
      if (!dialog.querySelector('[autofocus]') && dialog.hasAttribute('tabindex')) {
        dialog.focus({ preventScroll: true })
      }
    } else if (!readOpen() && dialog.open) {
      dialog.close()
    }
  }
  const stop = watch(readOpen, () => void sync(), { immediate: true })
  onBeforeUnmount(() => {
    stop()
    dialogRef.value?.removeEventListener('close', onNativeClose)
    outside = null
    previouslyFocused = null
  })
  function outsideDown(event: PointerEvent) {
    if ('closedBy' in HTMLDialogElement.prototype) return
    const dialog = event.currentTarget as HTMLDialogElement
    const rect = dialog.getBoundingClientRect()
    outside = event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom ? dialog : null
  }
  function outsideUp(event: PointerEvent) {
    if ('closedBy' in HTMLDialogElement.prototype) return
    const dialog = event.currentTarget as HTMLDialogElement
    const rect = dialog.getBoundingClientRect()
    if (outside === dialog && (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom)) dialog.close()
    outside = null
  }
  return { dialogRef, sync, outsideDown, outsideUp }
}
