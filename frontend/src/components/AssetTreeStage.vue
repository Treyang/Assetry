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
    <div class="tree-heading"><h2 id="asset-tree-title">资产树</h2><button type="button" class="btn btn-subtle" @click="paused = !paused"><IconSvg :name="paused ? 'play' : 'pause'" />{{ paused ? '继续动态' : '暂停动态' }}</button></div>
    <div class="tree-viewport">
      <div class="tree-world" :class="{ 'is-paused': paused || reducedMotion || machinePaused }">
        <svg class="tree-lines" viewBox="0 0 960 520" aria-hidden="true">
          <path class="ground-line" d="M100 442H860" />
          <path class="trunk" d="M480 442V340" />
          <g v-for="branch in branches" :key="branch.mount.uid" :class="['branch-group', { 'is-hovered': hoveredUid === branch.mount.uid, 'is-offline': branch.mount.state !== 'online' }]">
            <path class="branch-shadow" :d="`M480 370 C480 285 ${branch.x} 305 ${branch.x} ${branch.y + 45}`" />
            <path class="branch-path" :style="{ strokeWidth: `${Math.min(8, 2.5 + Math.sqrt(branch.mount.itemCount) / 3)}px` }" :d="`M480 370 C480 285 ${branch.x} 305 ${branch.x} ${branch.y + 45}`" />
            <path class="branch-glint" :d="`M480 370 C480 285 ${branch.x} 305 ${branch.x} ${branch.y + 45}`" />
            <circle v-for="leaf in branch.leaves" :key="leaf" class="leaf-dot" :cx="branch.x + ((leaf % 3) - 1) * 25" :cy="branch.y - 24 - Math.floor(leaf / 3) * 13" :r="leaf % 2 ? 3 : 2" />
          </g>
        </svg>
        <button v-for="branch in branches" :key="branch.mount.uid" type="button" class="mount-node" :class="{ 'is-hovered': hoveredUid === branch.mount.uid, 'is-offline': branch.mount.state !== 'online' }" :style="{ left: `${branch.x / 9.6}%`, top: `${branch.y / 5.2}%` }" :title="`${branch.mount.rootPath} · ${branch.mount.itemCount} 项`" @mouseenter="hoveredUid = branch.mount.uid" @mouseleave="hoveredUid = ''" @focus="hoveredUid = branch.mount.uid" @blur="hoveredUid = ''" @click="emit('select-mount', branch.mount.uid)"><IconSvg :name="branch.mount.kind === 'system_inbox' ? 'inbox' : 'folder'" /><span>{{ branch.mount.name }}</span><small>{{ branch.mount.itemCount }} 项</small></button>
        <button type="button" class="hub-node" title="返回虚拟画廊" @click="emit('show-gallery')"><span class="hub-symbol"><IconSvg name="logo" /></span><span class="hub-copy"><strong>Hub 资产库</strong><span>{{ assetCount }} 项</span></span><IconSvg name="gallery" /></button>
      </div>
      <div v-if="hovered" class="node-detail" role="status"><strong>{{ hovered.name }}</strong><span>{{ hovered.rootPath }}</span></div>
    </div>
  </section>
</template>

<style scoped>
.tree-stage { flex: 1; min-height: 0; overflow: auto; padding: 32px; background: var(--ds-background-primary); display: flex; flex-direction: column; gap: 24px; }
.tree-heading { display: flex; justify-content: space-between; gap: 24px; align-items: center; max-width: 1040px; width: 100%; margin: 0 auto; }
.tree-heading h2 { font-size: var(--ds-text-title); line-height: var(--ds-leading-title); font-weight: var(--ds-weight-semibold); letter-spacing: -.02em; margin: 0; text-wrap: balance; }
.tree-viewport { position: relative; flex: 1; min-height: 420px; width: 100%; max-width: 1100px; margin: 0 auto; }
.tree-world { position: absolute; inset: 16px; }
.tree-lines { width: 100%; height: 100%; overflow: visible; }
.ground-line { stroke: var(--ds-border-strong); stroke-width: 1; stroke-dasharray: 2 8; }
.trunk { stroke: var(--ds-foreground-primary); stroke-width: 10; stroke-linecap: round; opacity: .68; }
.branch-shadow { stroke: var(--ds-background-primary); stroke-width: 14; fill: none; }
.branch-path { fill: none; stroke: var(--ds-accent); opacity: .35; stroke-linecap: round; transition: opacity 160ms var(--ds-easing-standard); }
.branch-group.is-hovered .branch-path { opacity: .75; }
.branch-group.is-offline .branch-path { stroke: var(--ds-border-strong); opacity: 1; stroke-dasharray: 4 8; }
.branch-glint { fill: none; stroke: var(--ds-accent); stroke-width: 1.5; stroke-linecap: round; stroke-dasharray: 4 70; opacity: .6; }
.branch-group.is-hovered .branch-glint { opacity: 1; stroke-width: 2; }
.leaf-dot { fill: var(--ds-accent); opacity: .42; }
.branch-group.is-offline .leaf-dot { fill: var(--ds-foreground-tertiary); opacity: .3; }
.branch-group.is-hovered .leaf-dot { opacity: .9; }
.mount-node { position: absolute; transform: translate(-50%, -50%); display: grid; grid-template-columns: 24px minmax(0, 1fr); align-items: center; column-gap: 8px; row-gap: 4px; padding: 12px 16px; background: var(--ds-background-elevated); border: var(--ds-border-width) solid var(--ds-border-strong); border-radius: var(--ds-radius-lg); color: var(--ds-foreground-primary); min-width: 144px; max-width: 200px; text-align: left; transition: border-color 160ms var(--ds-easing-standard); }
.mount-node > :first-child { grid-row: 1 / 3; color: var(--ds-accent); }
.mount-node > span:not(.icon-svg) { font-size: var(--ds-text-body); font-weight: var(--ds-weight-semibold); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; min-width: 0; }
.mount-node small { color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); font-variant-numeric: tabular-nums; white-space: nowrap; }
.mount-node.is-hovered { border-color: var(--ds-accent); }
.mount-node.is-offline { opacity: .65; }
.hub-node { position: absolute; left: 50%; top: 79%; transform: translate(-50%, -50%); display: flex; gap: 12px; align-items: center; padding: 12px 16px; border-radius: var(--ds-radius-3xl); border: var(--ds-border-width) solid var(--ds-border-strong); background: var(--ds-background-elevated); color: var(--ds-foreground-primary); }
.hub-symbol { width: 44px; height: 44px; border-radius: var(--ds-radius-lg); background: var(--ds-background-secondary); color: var(--ds-foreground-primary); display: grid; place-items: center; }
.hub-copy { display: flex; flex-direction: column; gap: 4px; text-align: left; white-space: nowrap; }
.hub-copy strong { font-size: var(--ds-text-body); font-weight: var(--ds-weight-semibold); }
.hub-copy span { font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); font-variant-numeric: tabular-nums; }
.hub-node > :last-child { color: var(--ds-foreground-secondary); margin-left: 8px; }
.node-detail { position: absolute; bottom: 16px; left: 50%; transform: translateX(-50%); display: flex; gap: 4px; flex-direction: column; text-align: center; padding: 12px 16px; border-radius: var(--ds-radius-lg); background: var(--ds-background-elevated); border: var(--ds-border-width) solid var(--ds-border-subtle); font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); max-width: 90%; }
.node-detail span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.node-detail strong { color: var(--ds-foreground-primary); font-weight: var(--ds-weight-semibold); }
@media (prefers-reduced-motion: no-preference) { .branch-glint { animation: light-travel 5s linear infinite; } .tree-world.is-paused .branch-glint { animation-play-state: paused; } .leaf-dot { transition: opacity 180ms var(--ds-easing-standard); } @keyframes light-travel { to { stroke-dashoffset: -148; } } }
@media (max-width: 840px) { .tree-stage { padding: 24px; }.mount-node { min-width: 112px; padding: 8px 12px; } }
</style>
