import { nextTick, onBeforeUnmount, ref, watch, type Ref } from 'vue'

/** 原生弹层生命周期与 WebKit 点击坐标轻关闭兜底。 */
export function useNativeDialog(open: Ref<boolean> | (() => boolean)) {
  const dialogRef = ref<HTMLDialogElement | null>(null)
  const readOpen = () => typeof open === 'function' ? open() : open.value
  let outside: HTMLDialogElement | null = null
  const sync = async () => {
    await nextTick()
    const dialog = dialogRef.value
    if (!dialog) return
    if (readOpen() && !dialog.open) dialog.showModal()
    else if (!readOpen() && dialog.open) dialog.close()
  }
  const stop = watch(readOpen, () => void sync(), { immediate: true })
  onBeforeUnmount(() => { stop(); outside = null })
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
