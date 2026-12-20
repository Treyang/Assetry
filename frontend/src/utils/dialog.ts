import { nextTick, onBeforeUnmount, ref, watch, type Ref } from 'vue'

export function useNativeDialog(open: Ref<boolean> | (() => boolean)) {
  const dialogRef = ref<HTMLDialogElement | null>(null)
  const readOpen = () => typeof open === 'function' ? open() : open.value
  let outside: HTMLDialogElement | null = null, previouslyFocused: HTMLElement | null = null
  const isOutside = (e: PointerEvent, d: HTMLDialogElement) => {
    const r = d.getBoundingClientRect()
    return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom
  }
  function restoreFocus() {
    const target = previouslyFocused; previouslyFocused = null
    if (target?.isConnected && !target.hasAttribute('disabled')) window.requestAnimationFrame(() => { if (target.isConnected) target.focus({ preventScroll: true }) })
  }
  const onNativeClose = () => restoreFocus()
  watch(dialogRef, (d, prev) => { prev?.removeEventListener('close', onNativeClose); d?.addEventListener('close', onNativeClose) })
  const sync = async () => {
    await nextTick()
    const d = dialogRef.value; if (!d) return
    if (readOpen() && !d.open) {
      previouslyFocused = document.activeElement instanceof HTMLElement ? document.activeElement : null
      d.showModal()
      if (!d.querySelector('[autofocus]') && d.hasAttribute('tabindex')) d.focus({ preventScroll: true })
    } else if (!readOpen() && d.open) d.close()
  }
  const stop = watch(readOpen, () => void sync(), { immediate: true })
  onBeforeUnmount(() => { stop(); dialogRef.value?.removeEventListener('close', onNativeClose); outside = null; previouslyFocused = null })
  const outsideDown = (e: PointerEvent) => { if ('closedBy' in HTMLDialogElement.prototype) return; const d = e.currentTarget as HTMLDialogElement; outside = isOutside(e, d) ? d : null }
  const outsideUp = (e: PointerEvent) => { if ('closedBy' in HTMLDialogElement.prototype) return; const d = e.currentTarget as HTMLDialogElement; if (outside === d && isOutside(e, d)) d.close(); outside = null }
  return { dialogRef, sync, outsideDown, outsideUp }
}
