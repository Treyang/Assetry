<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import type { MountDTO } from '../types/ipc'
import IconSvg from './IconSvg.vue'
const props = defineProps<{ mounts: MountDTO[]; assetCount: number }>()
const emit = defineEmits<{ 'select-mount': [mountUid: string]; 'show-gallery': [] }>()
const paused = ref(false)
const reducedMotion = ref(false)
const machinePaused = ref(document.documentElement.dataset.motionPaused === 'true')
const hoveredUid = ref('')
let media: MediaQueryList | null = null
let paceObserver: MutationObserver | null = null
const branches = computed(() => props.mounts.filter((mount) => mount.kind !== 'system_collections').map((mount, index, all) => {
  const ratio = all.length === 1 ? 0.5 : index / (all.length - 1)
  return { mount, x: 100 + ratio * 760, y: 110 + Math.abs(ratio - .5) * 100, leaves: Math.min(9, Math.max(2, Math.ceil(Math.sqrt(mount.itemCount)))) }
}))
const hovered = computed(() => props.mounts.find((mount) => mount.uid === hoveredUid.value))
function mediaChanged() { reducedMotion.value = media?.matches ?? false }
onMounted(() => {
  media = window.matchMedia('(prefers-reduced-motion: reduce)'); mediaChanged(); media.addEventListener('change', mediaChanged)
  paceObserver = new MutationObserver(() => { machinePaused.value = document.documentElement.dataset.motionPaused === 'true' })
  paceObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['data-motion-paused'] })
})
onBeforeUnmount(() => { media?.removeEventListener('change', mediaChanged); paceObserver?.disconnect() })
</script>

<template>
  <section class="tree-stage" aria-labelledby="asset-tree-title">
    <div class="tree-heading"><div><span class="concept-badge">概念占位 · 交互资产树（空间总览原型）</span><h2 id="asset-tree-title">让每一份灵感，各就其位。</h2><p>主干是资产库，分枝是真实挂载目录。点击文件夹即可进入。</p></div><button type="button" class="btn btn-subtle" @click="paused = !paused"><IconSvg :name="paused ? 'play' : 'pause'" />{{ paused ? '继续动态' : '暂停动态' }}</button></div>
    <div class="tree-viewport">
      <div class="tree-world" :class="{ 'is-paused': paused || reducedMotion || machinePaused }">
        <svg class="tree-lines" viewBox="0 0 960 520" aria-hidden="true">
          <defs><linearGradient id="branch-light" x1="0" y1="1" x2="0" y2="0"><stop offset="0" stop-color="var(--ds-accent)" stop-opacity=".65" /><stop offset="1" stop-color="var(--ds-accent)" stop-opacity=".14" /></linearGradient></defs>
          <path class="ground-line" d="M100 442H860" />
          <path class="trunk" d="M480 442V340" />
          <g v-for="branch in branches" :key="branch.mount.uid" :class="['branch-group', { 'is-hovered': hoveredUid === branch.mount.uid, 'is-offline': branch.mount.state !== 'online' }]">
            <path class="branch-shadow" :d="`M480 370 C480 285 ${branch.x} 305 ${branch.x} ${branch.y + 45}`" />
            <path class="branch-path" :style="{ strokeWidth: `${Math.min(8, 2.5 + Math.sqrt(branch.mount.itemCount) / 3)}px` }" :d="`M480 370 C480 285 ${branch.x} 305 ${branch.x} ${branch.y + 45}`" />
            <path class="branch-glint" :d="`M480 370 C480 285 ${branch.x} 305 ${branch.x} ${branch.y + 45}`" />
            <circle v-for="leaf in branch.leaves" :key="leaf" class="leaf-dot" :cx="branch.x + ((leaf % 3) - 1) * 25" :cy="branch.y - 24 - Math.floor(leaf / 3) * 13" :r="leaf % 2 ? 3 : 2" />
          </g>
        </svg>
        <button v-for="branch in branches" :key="branch.mount.uid" type="button" class="mount-node" :class="{ 'is-hovered': hoveredUid === branch.mount.uid, 'is-offline': branch.mount.state !== 'online' }" :style="{ left: `${branch.x / 9.6}%`, top: `${branch.y / 5.2}%` }" :title="`${branch.mount.rootPath} · ${branch.mount.itemCount} 项`" @mouseenter="hoveredUid = branch.mount.uid" @mouseleave="hoveredUid = ''" @focus="hoveredUid = branch.mount.uid" @blur="hoveredUid = ''" @click="emit('select-mount', branch.mount.uid)"><IconSvg :name="branch.mount.kind === 'system_inbox' ? 'inbox' : 'folder'" :size="18" /><span>{{ branch.mount.name }}</span><small>{{ branch.mount.itemCount }} 项 · {{ branch.mount.state === 'online' ? branch.mount.capability === 'read_only' ? '只读' : '在线' : '离线' }}</small></button>
        <button type="button" class="hub-node" title="返回虚拟画廊" @click="emit('show-gallery')"><span class="hub-symbol"><IconSvg name="logo" :size="22" /></span><span class="hub-copy"><strong>Hub 资产库</strong><span>{{ assetCount }} 项正式资产</span></span><IconSvg name="gallery" /></button>
      </div>
      <div v-if="hovered" class="node-detail" role="status"><strong>{{ hovered.name }}</strong><span>{{ hovered.rootPath }}</span><span>{{ hovered.itemCount }} 项 · {{ hovered.state === 'online' ? '目录在线' : '目录离线，可重新指定位置' }} · {{ hovered.capability === 'read_only' ? '只读保护' : '可写' }}</span></div>
    </div>
    <div class="tree-foot"><span><i class="status-dot" />真实目录与条目计数</span><span>悬停查看路径 · 点击进入目录</span></div>
  </section>
</template>

<style scoped>
.tree-stage { flex: 1; min-height: 0; overflow: auto; padding: 32px; background: radial-gradient(ellipse at 50% 40%, var(--ds-accent-tint), transparent 60%), var(--ds-background-primary); display: flex; flex-direction: column; }
.tree-heading { display: flex; justify-content: space-between; gap: 20px; align-items: flex-start; max-width: 1040px; width: 100%; margin: 0 auto; }.concept-badge { color: var(--ds-accent); font-size: 11px; font-weight: 600; }.tree-heading h2 { font-size: 26px; font-weight: 600; letter-spacing: -.04em; margin: 12px 0 6px; text-wrap: balance; }.tree-heading p { color: var(--ds-foreground-secondary); margin: 0; font-size: 12px; }.tree-viewport { position: relative; flex: 1; min-height: 420px; width: 100%; max-width: 1100px; margin: 0 auto; }.tree-world { position: absolute; inset: 16px; }.tree-lines { width: 100%; height: 100%; overflow: visible; }.ground-line { stroke: var(--ds-border-strong); stroke-width: 1; stroke-dasharray: 2 8; }.trunk { stroke: var(--ds-foreground-primary); stroke-width: 10; stroke-linecap: round; opacity: .68; }.branch-shadow { stroke: var(--ds-background-primary); stroke-width: 14; fill: none; }.branch-path { fill: none; stroke: url(#branch-light); stroke-linecap: round; transition: opacity 160ms var(--ds-easing-standard); }.branch-group.is-offline .branch-path { stroke: var(--ds-border-strong); stroke-dasharray: 4 8; }.branch-glint { fill: none; stroke: var(--ds-accent); stroke-width: 1.4; stroke-linecap: round; stroke-dasharray: 4 70; opacity: .6; }.branch-group.is-hovered .branch-glint { opacity: 1; stroke-width: 2; }.leaf-dot { fill: var(--ds-accent); opacity: .42; }.branch-group.is-offline .leaf-dot { fill: var(--ds-foreground-tertiary); opacity: .3; }.branch-group.is-hovered .leaf-dot { opacity: .9; }.mount-node { position: absolute; transform: translate(-50%, -50%); display: grid; grid-template-columns: 24px minmax(0, 1fr); align-items: center; column-gap: 8px; row-gap: 4px; padding: 12px; background: var(--ds-background-elevated); border: 1px solid var(--ds-border-strong); border-radius: 12px; color: var(--ds-foreground-primary); min-width: 136px; max-width: 180px; text-align: left; box-shadow: var(--ds-shadow-raised); transition: border-color 160ms var(--ds-easing-standard), box-shadow 160ms var(--ds-easing-standard); }.mount-node > :first-child { grid-row: 1 / 3; color: var(--ds-accent); }.mount-node > span { font-size: 12px; font-weight: 550; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; min-width: 0; }.mount-node small { color: var(--ds-foreground-secondary); font-size: 9px; font-variant-numeric: tabular-nums; white-space: nowrap; }.mount-node.is-hovered { border-color: var(--ds-accent); box-shadow: var(--ds-shadow-menu); }.mount-node.is-offline { opacity: .65; }.hub-node { position: absolute; left: 50%; top: 79%; transform: translate(-50%, -50%); display: flex; gap: 12px; align-items: center; padding: 12px 16px 12px 12px; border-radius: 16px; border: 1px solid var(--ds-accent); background: var(--ds-background-elevated); color: var(--ds-foreground-primary); box-shadow: var(--ds-shadow-menu); }.hub-symbol { width: 44px; height: 44px; border-radius: 12px; background: var(--ds-accent-tint); color: var(--ds-accent); display: grid; place-items: center; }.hub-copy { display: flex; flex-direction: column; gap: 4px; text-align: left; white-space: nowrap; }.hub-copy strong { font-size: 13px; }.hub-copy span { font-size: 11px; color: var(--ds-foreground-secondary); font-variant-numeric: tabular-nums; }.hub-node > :last-child { color: var(--ds-foreground-secondary); margin-left: 12px; }.node-detail { position: absolute; bottom: 12px; left: 50%; transform: translateX(-50%); display: flex; gap: 8px; flex-direction: column; text-align: center; padding: 8px 12px; border-radius: 8px; background: var(--ds-background-elevated); border: 1px solid var(--ds-border-strong); font-size: 10px; color: var(--ds-foreground-secondary); max-width: 90%; }.node-detail span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }.node-detail strong { color: var(--ds-foreground-primary); }.tree-foot { display: flex; gap: 24px; color: var(--ds-foreground-tertiary); font-size: 10px; justify-content: center; }.tree-foot span { display: flex; gap: 6px; align-items: center; }.status-dot { width: 4px; height: 4px; border-radius: 50%; background: var(--ds-green); }
@media (prefers-reduced-motion: no-preference) { .branch-glint { animation: light-travel 5s linear infinite; } .tree-world.is-paused .branch-glint { animation-play-state: paused; } .leaf-dot { transition: opacity 180ms var(--ds-easing-standard); } @keyframes light-travel { to { stroke-dashoffset: -148; } } }
@media (max-width: 840px) { .tree-stage { padding: 20px; }.mount-node { min-width: 96px; padding: 8px; }.mount-node small { font-size: 8px; }.tree-heading h2 { font-size: 22px; } }
</style>
