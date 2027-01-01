<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import { assetryClient as api } from '../api/client'
import type { AssetTreeNodeDTO, AssetVersionDTO, ItemSummaryDTO, WorkDesk, WorkEdit, WorkPoint } from '../types/ipc'
import { useNativeDialog } from '../utils/dialog'
import IconSvg from './IconSvg.vue'
import WorkPreview from './WorkPreview.vue'

const props = defineProps<{ ids: string[]; readOnly: boolean }>()
const emit = defineEmits<{ close: []; changed: [] }>()
const { dialogRef } = useNativeDialog(() => true)
const desk = shallowRef<WorkDesk>(), versions = shallowRef<AssetVersionDTO[]>([]), branches = shallowRef<AssetTreeNodeDTO[]>([])
const busy = ref(false), error = ref(''), message = ref(''), title = ref(''), branch = ref(''), uid = ref('')
const note = ref(''), point = ref<WorkPoint>(), replaces = ref(0), preview = ref(0), start = ref(0)
const include = ref<string[]>([]), judgments = ref<number[]>([]), exporting = ref(false)
const needle = ref(''), results = shallowRef<ItemSummaryDTO[]>([]), searching = ref(false)
const files = computed(() => desk.value?.files ?? [])
const current = computed(() => files.value.find(f => f.uid === uid.value))
const pending = computed(() => files.value.filter(f => f.pending).map(f => f.uid))
const main = computed(() => desk.value?.work.main ?? '')
const mainReadOnly = computed(() => props.readOnly || files.value.some(f => f.uid === main.value && f.readOnly))
const blocked = computed(() => files.value.find(f => f.pending && f.readOnly))
const displayed = computed(() => desk.value?.pinned || desk.value?.latest || 0)
const compared = computed(() => versions.value.find(v => v.versionNum === preview.value))
const marks = computed(() => (desk.value?.work.marks ?? []).map((m,i) => ({ ...m, i, name: files.value.find(f => f.uid === m.uid)?.name })))
const currentMarks = computed(() => marks.value.filter(m => m.uid === uid.value))
const saved = computed(() => !!desk.value?.work.id && !pending.value.length)
const valid = computed(() => saved.value && current.value && !current.value.readOnly && !current.value.changed && !current.value.problem)
const history = ref<number>(), dragging = ref('')
watch([current, main, saved], async ([file, anchor, stored], _, cleanup) => {
  history.value = undefined
  if (!file || anchor || !stored || file.readOnly || file.problem || props.readOnly) return
  let active = true
  cleanup(() => { active = false })
  try {
    const result = await api.getAssetVersions(file.uid)
    if (active) history.value = result.latestVersion
  } catch (e) { if (active) error.value = String(e) }
})
function startDrag(e: DragEvent, id: string) {
  if (id !== uid.value || !valid.value || history.value !== 0 || !e.dataTransfer) { e.preventDefault(); return }
  dragging.value = id
  e.dataTransfer.setData('text/plain', current.value?.name ?? '')
}
function dropOn(id: string) {
  if (!dragging.value || dragging.value !== uid.value) return
  branch.value = id; dragging.value = ''
  void edit('adopt')
}
const drops = new Map<string,string>()
let unsubscribe = () => {}, live = true
function select(id: string) {
  uid.value = id; note.value = ''; point.value = undefined; replaces.value = 0
}
function showExport() {
  start.value = 0; include.value = []; judgments.value = []; exporting.value = true
  error.value = message.value = ''
}
async function run(action: () => Promise<void>) {
  if (busy.value) return
  busy.value = true; error.value = message.value = ''
  try { await action() } catch(e) { error.value = e instanceof Error ? e.message : String(e) }
  finally { busy.value = false }
}
async function load(id: string, ids: string[], focus = '', reset = false) {
  const d = await api.getWorkDesk({ id, ids })
  const vs = d.work.main && d.latest ? (await api.getAssetVersions(d.work.main)).versions : []
  if (!live) return
  const pendingBefore = pending.value
  const oldHash = current.value?.hash
  const same = !reset && d.work.id === desk.value?.work.id
  if (!same) { title.value = d.work.title; branch.value = ''; exporting.value = false }
  desk.value = d
  versions.value = vs ?? []
  if (!same || !preview.value) preview.value = d.pinned || d.latest
  const added = d.files.find(f => f.pending && !pendingBefore.includes(f.uid))
  const next = added?.uid || focus || (same && uid.value) || d.work.main
  const target = d.files.find(f => f.uid === next)?.uid ?? d.files[0]?.uid ?? ''
  if (!same || target !== uid.value) select(target)
  else if (oldHash !== current.value?.hash) { point.value = undefined; replaces.value = 0 }
  results.value = []; searching.value = false; needle.value = ''
}
const choice = computed(() => desk.value?.work.id || 'new')
function checkAfterFocus() {
  if (!busy.value && !exporting.value && !searching.value && desk.value && !pending.value.length) void reload()
}
const reload = () => run(() => load(desk.value ? choice.value : '', desk.value ? pending.value : props.ids))
function switchWork(id: string) {
  void run(() => load(id, id === 'new' ? props.ids : pending.value, '', true))
}
function addWithout(id: string) {
  void run(() => load(choice.value, pending.value.filter(p => p !== id)))
}
function add(ids: string[]) {
  return run(() => load(choice.value, [...pending.value,...ids], ids[0]))
}
async function edit(action: WorkEdit['action']) {
  const d = desk.value
  if (!d || props.readOnly) return
  await run(async () => {
    const id = await api.editWork({ id: choice.value, ids: pending.value, library:d.library, revision:d.work.revision, latest:d.latest,
      title:title.value, target:action === 'restore' ? main.value : uid.value, branch:branch.value, action,
      hashes:files.value.map(f => f.hash), text:note.value, point:point.value, replaces:replaces.value })
    emit('changed')
    await load(id, [], uid.value)
    if (action === 'mark' || action === 'accept') select(uid.value)
    title.value = desk.value?.work.title ?? ''
    if (action === 'adopt' || action === 'revise') preview.value = desk.value?.latest ?? 0
    message.value = ({save:'过程已保存',bind:'已沿用原有版本',adopt:'已精选',restore:'已恢复精选',revise:'已保存 V'+desk.value?.latest,relate:'已关联，原件保留',unlink:'已撤销关联',remove:'已移出，原件保留',mark:'已记录',accept:'已更新引用'})[action]
  })
}
function pin(num: number) {
  return run(async () => {
    await api.setAssetPinnedVersion({itemId:main.value, versionNum:num})
    emit('changed')
    await load(choice.value,[])
    message.value = num ? '已固定 V'+num : '已跟随最新'
  })
}
function search() {
  return run(async () => {
    const page = await api.search({scope:'all',query:needle.value.trim(),limit:60})
    results.value = page.groups.map(g => g.cover).filter(item => !files.value.some(f => f.uid === item.uid))
    searching.value = true
  })
}
async function take() {
  const d = desk.value
  if (!d) return
  await run(async () => {
    const path = await api.exportWork({ id:d.work.id, library:d.library, revision:d.work.revision,
      version:start.value, expected:start.value || displayed.value, files:include.value, marks:judgments.value })
    if (path) { message.value = '已导出到 ' + path; exporting.value = false }
  })
}
function close() {
  if (busy.value) return
  if (exporting.value) { exporting.value = false; return }
  dialogRef.value?.close()
}
onMounted(() => {
  window.addEventListener('focus',checkAfterFocus)
  void run(async () => {
    await load('',props.ids)
    branches.value = (await api.getAssetTree()).nodes.filter(n => n.nodeKind === 'branch')
  })
  unsubscribe = api.onWorkDrop(drop => {
    if (drop.begin && !exporting.value && !props.readOnly) drops.set(drop.begin, choice.value)
    if (!drop.end || !drops.has(drop.end)) return
    const origin = drops.get(drop.end)
    drops.delete(drop.end)
    if (origin !== choice.value) return
    if (busy.value || exporting.value || !drop.ids) { error.value = drop.message || '请从库内选入已收下的资料'; return }
    void add(drop.ids.split(',')).then(() => { message.value = drop.message || '' })
  })
})
onUnmounted(() => { live = false; unsubscribe(); window.removeEventListener('focus',checkAfterFocus) })
</script>

<template>
  <dialog ref="dialogRef" class="assetry-dialog work" aria-label="作品与版本" tabindex="-1" @cancel.prevent="close" @close="emit('close')" @keydown.stop>
    <header>
      <select v-if="desk && (desk.choices.length || !readOnly)" aria-label="切换作品" :value="choice" :disabled="busy || exporting" @change="switchWork(($event.target as HTMLSelectElement).value)">
        <option v-if="!readOnly || !desk.work.id" value="new">新建作品</option>
        <option v-for="w in desk.choices" :key="w.id" :value="w.id">{{ w.title }}{{ w.matches ? ' · 含所选资料' : '' }}</option>
      </select>
      <input v-if="desk && !exporting" v-model="title" class="field-input" :placeholder="files[0]?.name || '作品名称'" maxlength="160" aria-label="作品名称" :readonly="readOnly || !!blocked || busy" />
      <strong v-else-if="exporting">继续工作 · {{ desk?.work.title }}</strong>
      <button type="button" class="icon-btn" data-tooltip="关闭" aria-label="关闭" :disabled="busy" @click="close"><IconSvg name="close" /></button>
    </header>
    <fieldset v-if="desk && !exporting" :disabled="busy" class="columns">
      <aside class="scroller">
        <div class="row"><strong>过程资料 · {{ files.length }}</strong><button type="button" class="icon-btn" data-tooltip="重新核对" aria-label="重新核对" @click="reload"><IconSvg name="refresh" /></button></div>
        <form v-if="!readOnly" class="row" @submit.prevent="search">
          <input v-model="needle" class="field-input" placeholder="搜索主库" aria-label="搜索主库" @keydown.esc.stop="searching=false" />
          <button class="btn btn-subtle">查找</button>
        </form>
        <template v-if="searching">
          <button class="btn btn-subtle" @click="searching=false">返回资料</button>
          <small v-if="!results.length">没有其他匹配的资料</small>
          <button v-for="it in results" :key="it.uid" class="entry" @click="add([it.uid])">＋ {{ it.title }}</button>
        </template>
        <template v-else>
          <button v-for="f in files" :key="f.uid" class="entry" :aria-pressed="uid === f.uid"
            :draggable="uid===f.uid && !readOnly && !!valid && !f.related && !main && history===0 && title===desk.work.title"
            @dragstart="startDrag($event,f.uid)" @dragend="dragging=''" @click="select(f.uid)">
            {{ f.name }}<small>{{ f.problem ? '不可用' : f.changed ? '有变化' : f.readOnly ? '只读' : f.pending ? '待保存' : f.uid === main ? '主成果' : f.related ? '关联作品' : '手稿' }}</small>
          </button>
          <small v-if="!readOnly">文件可直接拖入窗口</small>
        </template>
      </aside>
      <section class="center">
        <div class="compare">
          <WorkPreview v-if="compared" :version="compared" :main="main" :points="marks.filter(m => m.hash === compared?.snapshotSha && m.uid === (desk?.work.sources?.[preview] || main) && m.point).map(m => m.point!)" />
          <WorkPreview v-if="current" :file="current" :editable="!!valid && !readOnly" :points="[...currentMarks.filter(m => m.hash === current?.hash && m.point).map(m => m.point!), ...(point ? [point] : [])]" @mark="point=$event" />
        </div>
        <div v-if="versions.length" class="row strip scroller">
          <button v-for="v in versions" :key="v.versionNum" :aria-pressed="preview===v.versionNum" class="btn btn-subtle" @click="preview=v.versionNum">V{{ v.versionNum }}{{ v.versionNum===displayed ? ' · 展示' : '' }}</button>
        </div>
        <div class="row" v-if="saved && compared && !mainReadOnly">
          <button v-if="preview!==desk.pinned" class="btn btn-subtle" @click="pin(preview)">固定 V{{ preview }}</button>
          <button v-if="desk.pinned" class="btn btn-subtle" @click="pin(0)">跟随最新</button>
        </div>
      </section>
      <aside v-if="current" class="scroller">
        <template v-if="!readOnly">
          <template v-if="!saved || title !== desk.work.title">
            <small v-if="blocked">{{ blocked.name }} 所在文件夹只读，无法加入作品</small>
            <button v-else class="btn btn-primary" @click="edit('save')">保存过程</button>
            <button v-if="current.pending && files.length>1" class="btn btn-subtle" @click="addWithout(current.uid)">移出待选</button>
          </template>
          <template v-else>
            <button v-if="!main && valid && !current.related && history" class="btn btn-primary" @click="edit('bind')">沿用已有的 {{ history }} 个版本</button>
            <div v-else-if="dragging" class="targets">
              <strong>拖到分支精选</strong>
              <button class="entry" @dragover.prevent @drop.prevent="dropOn('')">主干</button>
              <button v-for="b in branches" :key="b.id" class="entry" @dragover.prevent @drop.prevent="dropOn(b.id)">{{ b.name }}</button>
            </div>
            <template v-else-if="(!main && valid && !current.related && history===0) || (main && !mainReadOnly && !desk.active)">
              <select v-model="branch" aria-label="精选到分支"><option value="">主干</option><option v-for="b in branches" :key="b.id" :value="b.id">{{ b.name }}</option></select>
              <button v-if="main" class="btn btn-primary" @click="edit('restore')">恢复精选</button>
              <button v-else-if="valid && !current.related" class="btn btn-primary" @click="edit('adopt')">选为采用稿并精选</button>
            </template>
            <button v-else-if="desk.active && !mainReadOnly && valid && !current.related && current.hash!==versions.at(-1)?.snapshotSha" class="btn btn-primary" @click="edit('revise')">保存为新版本</button>
            <button v-if="current.changed && !current.readOnly" class="btn btn-subtle" @click="edit('accept')">手稿已变化 · 接受当前内容</button>
            <template v-if="uid !== main">
              <button v-if="!current.readOnly" class="btn btn-subtle" @click="edit(current.related ? 'unlink' : 'relate')">{{ current.related ? '撤销关联' : '作为关联作品' }}</button>
              <button v-if="files.length>1" class="btn btn-subtle" @click="edit('remove')">移出作品</button>
            </template>
            <template v-if="valid">
              <strong>{{ replaces ? '更正判断' : '判断与问题' }}</strong>
              <textarea v-model="note" class="field-input" rows="3" maxlength="4000" aria-label="判断与问题" :placeholder="current.kind==='image' ? '可在手稿上圈选，也可只写文字' : '记录选择或未解决的问题'" />
              <div class="row">
                <button v-if="point" class="btn btn-subtle" @click="point=undefined">清除圈选</button>
                <button class="btn btn-subtle" :disabled="!point && !note.trim()" @click="edit('mark')">记录</button>
              </div>
            </template>
          </template>
        </template>
        <small v-if="current.problem">{{ current.problem }}</small>
        <div v-for="m in currentMarks" :key="m.i" class="mark">
          <small>{{ m.hash!==current.hash ? '较早的稿件 · ' : '' }}{{ m.replaces ? '更正第 '+m.replaces+' 条' : '记录 '+(m.i+1) }}</small>
          {{ m.text || '局部圈选' }}
          <button v-if="valid && !readOnly && m.hash===current.hash" class="text-button" @click="note=m.text; point=m.point; replaces=m.i+1">更正</button>
        </div>
      </aside>
    </fieldset>
    <fieldset v-else-if="desk" :disabled="busy" class="export scroller">
      <template v-if="versions.length">
        <strong>从哪个版本继续</strong>
        <select v-model="start" aria-label="起始版本">
          <option :value="0">展示版 · V{{ displayed }}</option>
          <option v-for="v in versions" :key="v.versionNum" :value="v.versionNum">V{{ v.versionNum }}</option>
        </select>
      </template>
      <strong>一并带走的资料</strong>
      <label v-for="f in files" :key="f.uid"><input v-model="include" type="checkbox" :value="f.uid" :disabled="!!f.problem || f.changed" />{{ f.name }} {{ f.problem || (f.changed ? '请先核对变化' : '') }}</label>
      <strong v-if="marks.length">判断与问题</strong>
      <label v-for="m in marks" :key="m.i"><input v-model="judgments" type="checkbox" :value="m.i" :disabled="!m.name" />{{ m.name || '已移出' }} · {{ m.text || '局部圈选' }}{{ m.replaces ? '（更正）' : '' }}</label>
    </fieldset>
    <footer>
      <span :role="error ? 'alert' : 'status'">{{ busy ? '正在处理…' : error || message }}</span>
      <button v-if="!desk && !busy" class="btn btn-subtle" @click="reload">重试</button>
      <button v-if="saved && !exporting" class="btn btn-primary" :disabled="busy" @click="showExport">继续工作</button>
      <template v-if="exporting">
        <button class="btn btn-subtle" :disabled="busy" @click="exporting=false">返回</button>
        <button class="btn btn-primary" :disabled="busy || (!displayed && !include.length && !judgments.length)" @click="take">导出到新文件夹</button>
      </template>
    </footer>
  </dialog>
</template>
<style scoped>
dialog.work { width:min(1120px,calc(100vw - 40px)); height:min(720px,calc(100dvh - 56px)); font-size:var(--ds-text-body) }
header,footer,.row { display:flex; align-items:center; gap:8px; min-width:0 }
header,footer { padding:12px 16px; min-height:56px }
header select { max-width:32% }
header .icon-btn,footer .btn:first-of-type,.row .icon-btn { margin-left:auto }
input.field-input { flex:1; min-width:0 }
fieldset { border:0; margin:0; padding:0; min-width:0; min-height:0 }
.columns { flex:1; display:grid; grid-template-columns:minmax(168px,20%) minmax(0,1fr) minmax(196px,23%); overflow:hidden }
aside,.center,.export { display:flex; flex-direction:column; gap:12px; padding:16px; min-height:0; min-width:0 }
aside,.export { overflow:auto }
aside>* { flex-shrink:0 }
.targets { display:grid; gap:4px }
.center { padding-inline:4px }
.compare { display:flex; min-height:0; gap:8px; flex:1 }
.compare>* { flex:1 }
.strip { overflow:auto; flex-shrink:0 }
select, .field-input { background:var(--ds-background-secondary); color:inherit; border:var(--ds-border-width) solid var(--ds-border-subtle); border-radius:var(--ds-radius-md); padding:8px; font:inherit; max-width:100%; min-width:0 }
textarea { resize:vertical }
.entry,.mark { text-align:left; overflow-wrap:anywhere; padding:8px; border-radius:var(--ds-radius-md); white-space:pre-wrap }
.entry { color:inherit; background:transparent; border:0; font:inherit; cursor:pointer }
.entry:hover { background:var(--ds-background-secondary) }
[aria-pressed="true"] { background:var(--ds-accent-tint); color:var(--ds-accent); font-weight:600 }
small { display:block; color:var(--ds-foreground-secondary); font-size:var(--ds-text-mini); margin-top:4px }
.export { width:min(560px,100%); margin:auto; gap:16px }
label { display:flex; align-items:center; gap:8px; overflow-wrap:anywhere }
footer span { overflow-wrap:anywhere; user-select:text; max-height:64px; overflow:auto }
[role="alert"] { color:var(--ds-danger-foreground) }
@media(max-width:880px){.compare {flex-direction:column} aside { padding:8px } }
</style>
