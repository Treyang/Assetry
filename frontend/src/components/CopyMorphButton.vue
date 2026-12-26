<script setup lang="ts">
import { onBeforeUnmount, ref } from 'vue'
import IconSvg from './IconSvg.vue'
import { COPY_MORPH_HOLD_MS } from '../utils/magneticSlider'

const props = withDefaults(defineProps<{ label: string; icon?: 'copy' | 'link'; iconSize?: number; iconOnly?: boolean; disabled?: boolean; buttonClass?: string; action?: () => Promise<boolean> | boolean }>(), { icon: 'copy', iconSize: 18, iconOnly: false, disabled: false, buttonClass: 'btn btn-subtle', action: undefined })
const emit = defineEmits<{ copy: []; 'copy-failed': [] }>()
const copied = ref(false)
let holdTimer = 0
function showCopied() { copied.value = true; window.clearTimeout(holdTimer); holdTimer = window.setTimeout(() => { copied.value = false }, COPY_MORPH_HOLD_MS) }
async function onClick() {
  if (props.disabled) return
  if (props.action) { if (await props.action()) showCopied(); else emit('copy-failed'); return }
  emit('copy')
}
onBeforeUnmount(() => window.clearTimeout(holdTimer))
defineExpose({ showCopied })
</script>
<template>
  <button type="button" :class="[buttonClass, 'copy-morph', { 'is-copied': copied, 'is-icon-only': iconOnly }]" :disabled="disabled" :title="iconOnly ? undefined : (copied ? '已复制' : label)" :data-tooltip="iconOnly ? (copied ? '已复制' : label) : undefined" :aria-label="copied ? '已复制' : label" @click="onClick">
    <span class="copy-morph-layer is-idle" aria-hidden="true"><IconSvg :name="icon" :size="iconSize" /><template v-if="!iconOnly">{{ label }}</template></span>
    <span class="copy-morph-layer is-done" aria-hidden="true"><IconSvg name="check" :size="iconSize" /><template v-if="!iconOnly">已复制</template></span>
    <span class="sr-only" role="status">{{ copied ? '已复制' : '' }}</span>
  </button>
</template>
<style scoped>
.copy-morph { display: inline-grid; }
.copy-morph-layer { grid-area: 1 / 1; display: inline-flex; align-items: center; justify-content: center; gap: 8px; transition: opacity 150ms ease-out, transform 150ms ease-out; }
.copy-morph-layer.is-done { opacity: 0; transform: translateY(4px); }
.copy-morph.is-copied .copy-morph-layer.is-idle { opacity: 0; transform: translateY(-4px); }
.copy-morph.is-copied .copy-morph-layer.is-done { opacity: 1; transform: none; color: var(--ds-green-foreground); }
.copy-morph.is-icon-only .copy-morph-layer { gap: 0; }
@media (prefers-reduced-motion: reduce) { .copy-morph-layer { transition: opacity 150ms ease-out; transform: none; } .copy-morph.is-copied .copy-morph-layer.is-idle { transform: none; } }
html[data-motion-paused='true'] .copy-morph-layer { transition: opacity 150ms ease-out; transform: none; }
</style>
