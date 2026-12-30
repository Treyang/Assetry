import { nextTick, onBeforeUnmount, onMounted, watch, type Ref } from 'vue'
import type { ItemGroupDTO } from '../types/ipc'

// 只在结果集或视图改变时拍下当前帧。保留虚拟布局的 transform，独立插值位移和缩放。
export function useCardMotion(root: Ref<HTMLElement | null>, groups: () => ItemGroupDTO[], mode = () => '') {
  let generation = 0
  const running = new Set<Animation>()
  function stop() {
    for (const a of running) a.cancel()
    running.clear()
  }
  function animate(node: HTMLElement, frames: Keyframe[], duration: number, delay = 0, remove = false) {
    const a = node.animate(frames, { duration, delay, fill: 'backwards', easing: 'cubic-bezier(.2,.75,.22,1)' })
    running.add(a)
    a.oncancel = a.onfinish = () => { running.delete(a); if (remove) node.remove() }
  }
  function snapshot(el: HTMLElement) {
    const box = el.getBoundingClientRect()
    const cards = new Map<string, { node: HTMLElement; rect: DOMRect }>()
    for (const node of el.querySelectorAll<HTMLElement>('[data-item-id]')) {
      const rect = node.getBoundingClientRect()
      if (rect.bottom > box.top && rect.top < box.bottom && rect.width && rect.height) cards.set(node.dataset.itemId!, { node, rect })
    }
    return cards
  }
  async function transition(first = false) {
    const el = root.value, seq = ++generation
    if (!el || !el.animate || matchMedia('(prefers-reduced-motion: reduce)').matches || document.documentElement.dataset.motionPaused === 'true') return stop()
    const old = first ? new Map<string, { node: HTMLElement; rect: DOMRect }>() : snapshot(el)
    stop()
    await nextTick()
    if (generation !== seq || root.value !== el) return
    const current = snapshot(el), bounds = el.getBoundingClientRect()
    const rows = [...new Set([...current.values()].map(c => c.rect.top))].sort((a,b) => a-b)
    for (const [id, {node,rect}] of current) {
      const from = old.get(id)?.rect
      old.delete(id)
      if (from) {
        const dx = from.left - rect.left, dy = from.top - rect.top
        if (dx || dy || from.width !== rect.width || from.height !== rect.height) {
          animate(node, [{ translate: dx+'px '+dy+'px', scale: from.width/rect.width+' '+from.height/rect.height }, { translate:'0px 0px', scale:'1' }], 300)
        }
      } else {
        const rank = rows.indexOf(rect.top) + Math.round((rect.left - bounds.left) / Math.max(120,rect.width))
        animate(node, [{opacity:0,translate:'0 8px'}, {opacity:1,translate:'0 0'}], 200, Math.min(144,18*rank))
      }
    }
    for (const {node,rect} of old.values()) {
      if (node.isConnected) continue
      // 退出层只保留静态内容，绝不克隆运行中的播放器或网页。
      node.querySelectorAll('audio,video,iframe,canvas').forEach(child => child.remove())
      node.removeAttribute('data-item-id')
      node.inert = true
      Object.assign(node.style,{position:'absolute',left:rect.left-bounds.left+'px',top:rect.top-bounds.top+el.scrollTop+'px',transform:'none',pointerEvents:'none'})
      el.append(node)
      animate(node,[{opacity:1},{opacity:0,translate:'0 8px'}],120,0,true)
    }
  }
  watch([groups,mode], ([next,view],[prev,last]) => {
    if (view === last && next.length >= prev.length && prev.length && prev.every((g,i) => g.cover.id === next[i].cover.id)) return
    void transition()
  })
  let motion: MutationObserver | undefined
  onMounted(() => {
    void transition(true)
    motion = new MutationObserver(() => { if (document.documentElement.dataset.motionPaused === 'true') stop() })
    motion.observe(document.documentElement,{attributes:true,attributeFilter:['data-motion-paused']})
  })
  onBeforeUnmount(() => {
    generation++
    motion?.disconnect()
    const el = root.value
    if (!el || !el.animate || matchMedia('(prefers-reduced-motion: reduce)').matches || document.documentElement.dataset.motionPaused === 'true') return stop()
    const cards = snapshot(el), stage = el.closest<HTMLElement>('.main-stage-body')
    stop()
    if (!stage) return
    const bounds = stage.getBoundingClientRect()
    for (const {node,rect} of cards.values()) {
      const copy = node.cloneNode(true) as HTMLElement
      copy.querySelectorAll('iframe,video,audio,canvas').forEach(child=>child.remove())
      copy.removeAttribute('data-item-id')
      copy.inert = true
      Object.assign(copy.style,{position:'absolute',left:rect.left-bounds.left+'px',top:rect.top-bounds.top+'px',transform:'none',pointerEvents:'none',animation:'none',zIndex:'1'})
      stage.append(copy)
      animate(copy,[{opacity:1},{opacity:0,translate:'0 8px'}],120,0,true)
    }
  })
}
