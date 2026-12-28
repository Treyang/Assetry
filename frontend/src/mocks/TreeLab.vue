<script setup lang="ts">
import { computed, nextTick, onMounted, onBeforeUnmount, ref, shallowRef } from 'vue'
import AssetTreeCanvas from '../components/AssetTreeCanvas.vue'
import IconSvg from '../components/IconSvg.vue'
import IconTooltipHost from '../components/IconTooltipHost.vue'
import { useNativeDialog } from '../utils/dialog.ts'
import { listAssets, displayVersion, commitVersion, moveNode, seasons, treeSeason, type Season, type TreeItem } from '../utils/assetTree.ts'
import { treeSamples } from './treeSamples.ts'

const tree=ref<InstanceType<typeof AssetTreeCanvas>>()
const example=ref(true), editing=ref(false), opened=ref(new Set<string>())
const selected=ref(''), version=ref(0), scope=ref<string|null>(null), query=ref('')
const notice=ref(''), error=ref(''), search=ref<HTMLInputElement>()
const local=location.protocol==='file:' && window.top===window
const storage='assetry.025.lab.2'
const today=ref(treeSeason(new Date()))
const previewSeason=ref<Season|''>('夏')
const appearance=computed(()=>previewSeason.value?{name:previewSeason.value,progress:.55}:today.value)
let midnight=0
function refreshDate(){
  clearTimeout(midnight)
  const date=new Date()
  today.value=treeSeason(date)
  midnight=window.setTimeout(refreshDate,date.setHours(24,0,0,0)-Date.now()+100)
}
onMounted(()=>{ refreshDate(); document.addEventListener('visibilitychange',refreshDate) })
onBeforeUnmount(()=>{ clearTimeout(midnight); document.removeEventListener('visibilitychange',refreshDate) })
let timer=0
function flash(message:string){
  notice.value=message
  clearTimeout(timer)
  timer=window.setTimeout(()=>notice.value='',3200)
}
function load(){
  if(local) {
    try {
      const data=localStorage.getItem(storage)
      if(data) return JSON.parse(data) as [TreeItem[],TreeItem[]]
    } catch { error.value='无法读取原型记录，已暂停保存。' }
  }
  return [treeSamples(),[]] as [TreeItem[],TreeItem[]]
}
const labs=shallowRef(load())
const rows=computed(()=>labs.value[example.value?0:1])
const assets=computed(()=>listAssets(rows.value))
const branches=computed(()=>rows.value.filter(r=>r.kind==='branch'))
const current=computed(()=>rows.value.find(r=>r.id===selected.value&&!r.retired))
const shown=computed(()=>current.value && displayVersion(current.value))
const viewing=computed(()=>current.value?.versions?.[version.value-1])
const gallery=computed(()=>scope.value!==null || !!query.value.trim())
const results=computed(()=>listAssets(rows.value,scope.value??'').filter(a=>
  [a.name,a.usage,displayVersion(a)?.body].join(' ').toLowerCase().includes(query.value.trim().toLowerCase())))
function publish(next:TreeItem[]){
  const pair:[TreeItem[],TreeItem[]]=example.value?[next,labs.value[1]]:[labs.value[0],next]
  if(error.value) return false
  if(local) {
    try { localStorage.setItem(storage, JSON.stringify(pair)) }
    catch { flash('保存失败，请检查本地存储权限和空间。'); return false }
  }
  labs.value=pair
  return true
}
function replace(item:TreeItem){
  return publish(rows.value.map(r=>r.id===item.id?item:r))
}
function select(item:TreeItem){
  selected.value=item.id
  version.value=item.pin??item.versions?.length??0
}
function toggle(id:string){
  if(opened.value.has(id)){
    for(const child of opened.value) if(path(child).some(b=>b.id===id)) opened.value.delete(child)
  }
  else opened.value.add(id)
  selected.value=''
}
let camera:{x:number;y:number;zoom:number}|undefined
let remembered={ id:'', version:0, focus:null as HTMLElement|null }
function showGallery(parent:string|null){
  if(!gallery.value) {
    camera=tree.value?.snapshot()
    remembered={id:selected.value,version:version.value,focus:document.activeElement as HTMLElement}
    selected.value=''
  }
  scope.value=parent
}
function back(){
  query.value='';scope.value=null
  selected.value=remembered.id;version.value=remembered.version
  nextTick(()=>{
    remembered.focus?.focus({preventScroll:true})
    if(camera) tree.value?.restore(camera)
  })
}
function filter(value:string){
  if(!gallery.value && value.trim()) showGallery(null)
  if(!value.trim() && scope.value===null && gallery.value) back()
  query.value=value
}
function switchLab(){
  selected.value=''; editing.value=false; query.value=''; scope.value=null
  example.value=!example.value
  previewSeason.value=example.value?'夏':''
  opened.value=new Set(example.value?[]:branches.value.map(b=>b.id))
  notice.value=''
}
function path(id:string) {
  const result:TreeItem[]=[]
  for(let b=branches.value.find(n=>n.id===id);b;b=branches.value.find(n=>n.id===b?.parent)) result.unshift(b)
  return result
}
function reveal(item:TreeItem){
  for(const b of path(item.parent)) opened.value.add(b.id)
  nextTick(()=>tree.value?.locate(item.id))
}
function move(id:string,parent:string,before=''){
  const next=moveNode(rows.value,id,parent,before)
  if(next===rows.value){ flash('无法把分支移入自身或子分支。'); return }
  if(publish(next)) { reveal(next.find(n=>n.id===id)!);flash('已调整位置，来源不变。') }
}
const mode=ref<''|'first'|'commit'|'arrange'|'preview'>('')
const {dialogRef}=useNativeDialog(()=>!!mode.value)
const name=ref(''), body=ref(''), note=ref(''), usage=ref(''), parent=ref(''), newBranch=ref(''), source=ref('')
const imageDraft=ref(false), loading=ref(false), previewImage=ref(false)
let readId=0
const formError=ref(''), candidate=ref(''), order=ref('')
const archive=computed(()=>rows.value.filter(n=>n.retired))
const candidates=computed(()=>branches.value.filter(b=>mode.value!=='arrange'||!path(b.id).some(p=>p.id===selected.value)))
const siblings=computed(()=>rows.value.filter(x=>x.parent===parent.value && !x.retired && x.id!==selected.value))
function start(action:'first'|'arrange'|'commit', item?:TreeItem){
  if(item) select(item)
  imageDraft.value=item?.kind==='image'
  mode.value=action;formError.value='';newBranch.value='';note.value='';candidate.value=''
  name.value=item?.name??'';usage.value=item?.usage??'';source.value=item?.source??''
  parent.value=item?.parent??'';body.value=item?.versions?.at(-1)?.body??''
  order.value=rows.value.slice(rows.value.findIndex(n=>n.id===item?.id)+1).find(n=>n.parent===parent.value&&!n.retired)?.id??''
}
function restore(){
  const item=archive.value.find(n=>n.id===candidate.value)
  if(item && replace({...item,retired:false})) {
    mode.value='';reveal(item);select(item);flash('已恢复精选，历史版本保留。')
  }
}
async function readFile(e:Event){
  const file=(e.target as HTMLInputElement).files?.[0]
  if(!file) return
  const request=++readId
  loading.value=false
  const image=/\.(png|jpe?g|webp)$/i.test(file.name)
  if((image && file.size>1048576)||(!image && (file.size>262144 || !/\.(md|txt)$/i.test(file.name))) || (mode.value==='commit'&&!image)){
    formError.value='请选择 1 MB 以内的 PNG、JPEG、WebP 图片，或 256 KB 以内的 TXT、MD 文本。'
    return
  }
  formError.value=''
  loading.value=true
  try {
    let content=''
    if(image){
      const data=await file.arrayBuffer()
      const bytes=new Uint8Array(data)
      const type=bytes[0]===137?'png':bytes[0]===255?'jpeg':'webp'
      content=await new Promise<string>((resolve,reject)=>{
        const reader=new FileReader()
        reader.onload=()=>resolve(String(reader.result))
        reader.onerror=()=>reject(reader.error)
        reader.readAsDataURL(new Blob([data],{type:'image/'+type}))
      })
      const img=new Image()
      img.src=content
      await img.decode()
      if(img.naturalWidth*img.naturalHeight>24000000) throw Error('图片像素过多')
    }else content=new TextDecoder('utf-8',{fatal:true}).decode(await file.arrayBuffer())
    if(request!==readId)return
    body.value=content;imageDraft.value=image
    if(mode.value==='first'){source.value=file.name;name.value=file.name.replace(/\.\w+$/,'')}
  } catch { if(request===readId)formError.value='读取失败，请确认图片可用且不超过 2400 万像素，或选择 UTF-8 文本。' }
  finally { if(request===readId) loading.value=false }
}
function save(){
  if(loading.value)return
  const item=current.value
  const date=new Date().toLocaleDateString('sv-SE')
  const title=name.value.trim()
  if(candidate.value){restore();return}
  if(!title || (mode.value!=='arrange' && !body.value.trim())) {formError.value='请填写名称和内容。';return}
  if(mode.value==='commit' && item){
    if(item.kind==='palette' && !body.value.trim().split('\n').every(c=>CSS.supports('color',c.trim()))){
      formError.value='每行填写一个有效色值，例如 #28784a。'
      return
    }
    if(body.value===item.versions?.at(-1)?.body){formError.value='内容和最新版本相同，请先修改内容。';return}
    const next=commitVersion(item,body.value,note.value,date)
    if(!replace(next)){formError.value='保存失败，已保留草稿。';return}
    version.value=next.versions!.length
    nextTick(()=>document.querySelector('.film button:last-child')?.scrollIntoView({block:'nearest',inline:'nearest'}))
    flash('已保存 V'+version.value+(next.pin?'，仍展示 V'+next.pin:''))
  } else {
    const target=parent.value
    const list=[...rows.value]
    let dest=target
    if(newBranch.value.trim()){
      dest='b'+Date.now()
      list.push({parent:target,id:dest,name:newBranch.value.trim(),kind:'branch'})
    }
    let updated:TreeItem, next:TreeItem[]
    if(mode.value==='arrange' && item){
      updated={...item,name:title,parent:dest}
      next=moveNode(list,item.id,dest,dest===target?order.value:'')
      if(next===list){formError.value='请重新选择位置。'; return}
      next=next.map(n=>n.id===item.id?updated:n)
    }else{
      updated=commitVersion({id:'a'+Date.now(),parent:dest,name:title,kind:imageDraft.value?'image':'note',source:source.value||'手动输入',usage:usage.value.trim()},body.value,'首次精选',date)
      next=[updated,...list]
    }
    if(!publish(next)){formError.value='保存失败，已保留草稿。';return}
    reveal(updated)
    if(mode.value==='first') select(updated)
    else selected.value=''
    flash(mode.value==='first'?'已保存 V1':'已更新编排')
  }
  mode.value=''
}
function retire(item:TreeItem){
  if(replace({...item,retired:true})){
    selected.value=''
    if(gallery.value && !results.value.length) back()
    flash('已取消精选，记录可从「设为资产」恢复。')
  }
}
const previewBody=ref(''), previewTitle=ref('')
function preview(item:TreeItem, history=false){
  const slice=history?viewing.value:displayVersion(item)
  formError.value=''
  if(!slice?.body){flash('快照不可用，请连接来源所在的磁盘。');return}
  previewImage.value=item.kind==='image'
  previewBody.value=slice.body
  previewTitle.value=item.name+' · V'+(history?version.value:item.pin??item.versions?.length)
  mode.value='preview'
}
async function copy(item:TreeItem){
  const slice=displayVersion(item)
  if(!slice?.body)return
  try{
    if(item.kind==='image'){
      const img=new Image()
      img.src=slice.body
      const png=img.decode().then(()=>new Promise<Blob>((resolve,reject)=>{
        const c=document.createElement('canvas')
        c.width=img.naturalWidth;c.height=img.naturalHeight
        c.getContext('2d')!.drawImage(img,0,0)
        c.toBlob(b=>b?resolve(b):reject(Error('无法生成图片')))
      }))
      await navigator.clipboard.write([new ClipboardItem({'image/png':png})])
    }else await navigator.clipboard.writeText(slice.body)
    flash('已复制展示版')
  }
  catch {
    preview(item);await nextTick()
    dialogRef.value?.querySelector('textarea')?.select()
    formError.value=previewImage.value?'无法访问剪贴板，请右键复制图片。':'无法直接访问剪贴板，按 ⌘C 复制选中内容。'
  }
}
function keyboard(e:KeyboardEvent){
  if(mode.value||e.isComposing)return
  if(e.key==='Escape'){
    if(selected.value) selected.value=''
    else if(gallery.value) back()
    else editing.value=false
  }
  if(e.target instanceof HTMLInputElement || e.target instanceof HTMLSelectElement)return
  if(e.key==='/'&&search.value){e.preventDefault();search.value.focus()}
  if(e.code==='Space'&&!e.defaultPrevented&&current.value && !editing.value && !(e.target instanceof HTMLButtonElement)){
    e.preventDefault();preview(current.value)
  }
}
onMounted(()=>window.addEventListener('keydown',keyboard))
onBeforeUnmount(()=>{clearTimeout(timer);window.removeEventListener('keydown',keyboard)})
</script>
<template>
  <main class="lab">
    <header>
      <button v-if="gallery" @click="back"><IconSvg name="arrow-left" :size="16"/>返回树</button>
      <button v-else class="switch" @click="switchLab"><IconSvg name="tree" :size="18"/>{{example?'示例树':'试用树'}}<small>{{example?'切到试用树':'看示例'}}</small></button>
      <label v-if="assets.length&&!editing" class="query"><IconSvg name="search" :size="16"/>
        <input ref="search" type="search" :value="query" :placeholder="scope===null?'搜索资产':'在分支内搜索'" @input="filter(($event.target as HTMLInputElement).value)">
      </label>
      <span v-else class="space"/>
      <template v-if="!gallery">
        <button v-if="assets.length" :aria-pressed="editing" @click="editing=!editing;selected=''"><IconSvg name="move" :size="16"/>{{editing?'完成':'编排'}}</button>
        <button v-if="!editing && assets.length" class="primary" @click="start('first')"><IconSvg name="plus" :size="16"/>设为资产</button>
      </template>
      <button v-if="current&&!editing" data-tooltip="收起详情" aria-label="收起详情" @click="selected=''"><IconSvg name="panel-right" :size="18"/></button>
    </header>
    <div v-if="notice||error" role="status">{{ error||notice }}</div>
    <div class="work">
      <section class="stage">
        <AssetTreeCanvas v-if="assets.length" :key="String(example)" ref="tree" :start-expanded="!local && example" :rows="rows" :opened="opened" :selected="selected" :editing="editing"
          :season="appearance" :inert="gallery" @toggle="toggle" @gallery="showGallery" @move="move" @blank="selected=''"
          @pick="editing?start('arrange',$event):select($event)" @preview="preview"/>
        <div v-else class="empty">
          <IconSvg name="tree" :size="40"/>
          <h2>哪份内容，下次还会用？</h2>
          <p>从一条经验、一份模板或一个流程开始。</p>
          <button class="primary" @click="start('first')"><IconSvg name="plus" :size="16"/>设为资产</button>
        </div>
        <section v-if="gallery" class="gallery">
          <p>{{branches.find(n=>n.id===scope)?.name??'全部资产'}}　{{results.length}} 份</p>
          <div class="grid">
            <button v-for="a in results" :key="a.id" :class="{active:selected===a.id}" @click="editing?start('arrange',a):select(a)" @dblclick="!editing&&preview(a)" @keydown.space.prevent="!editing&&preview(a)">
              <img v-if="a.kind==='image'" :src="displayVersion(a)?.body" loading="lazy" :alt="a.name">
              <span v-else-if="a.kind==='palette'" class="strip"><i v-for="c in displayVersion(a)?.body.split('\n')" :key="c" :style="{backgroundColor:c}"/></span>
              <span v-else class="snippet">{{displayVersion(a)?.body||'快照离线'}}</span>
              <span class="caption">{{a.name}} <small>V{{a.pin??a.versions?.length}}</small></span>
            </button>
          </div>
          <div v-if="!results.length" class="empty">没有匹配的资产，试试其他关键词。</div>
        </section>
      </section>
      <aside v-if="current?.versions && !editing">
        <small>{{path(current.parent).map(n=>n.name).join('　/　')||'主干'}}</small>
        <h2>{{current.name}}</h2>
        <p v-if="current.usage">{{current.usage}}</p>
        <div class="row"><strong>优化记录</strong><small>{{current.pin?'固定':'跟随最新'}} · 展示 V{{current.pin??current.versions.length}}</small></div>
        <div class="film">
          <button v-for="(v,i) in current.versions" :key="i" :aria-pressed="version===i+1" @click="version=i+1">
            <b>V{{i+1}} <em v-if="v===shown">展示中</em><em v-if="i===current.versions.length&&v!==shown">最新</em></b>
            <img v-if="current.kind==='image'" :src="v.body" :alt="'版本 '+(i+1)" loading="lazy">
            <span v-if="current.kind==='palette'" class="strip"><i v-for="c in v.body.split('\n')" :key="c" :style="{backgroundColor:c}"/></span>
            <small>{{v.date}}</small><span>{{v.note||'未填写说明'}}</span>
          </button>
        </div>
        <template v-if="viewing?.body">
          <div class="row"><strong>V{{version}} · {{version===current.versions.length?'最新提交':'历史快照'}}</strong>
            <button @click="formError='';preview(current,true)" aria-label="放大预览" data-tooltip="放大预览"><IconSvg name="eye" :size="16"/></button>
          </div>
          <span v-if="current.kind==='palette'" class="strip"><i v-for="c in viewing.body.split('\n')" :key="c" :style="{backgroundColor:c}"/></span>
          <img v-if="current.kind==='image'" :src="viewing.body" :alt="current.name" @dblclick="preview(current,true)">
          <pre v-else @dblclick="preview(current,true)">{{viewing.body}}</pre>
          <div class="actions">
            <button v-if="current.pin!==version" @click="replace({...current,pin:version})"><IconSvg name="lock" :size="14"/>固定展示 V{{version}}</button>
            <button v-if="current.pin" @click="replace({...current,pin:undefined})">跟随最新</button>
          </div>
          <div class="actions">
            <button v-if="shown?.body" @click="copy(current)"><IconSvg name="copy" :size="16"/>复制 V{{current.pin??current.versions.length}}</button>
            <button v-if="!current.offline" class="primary" @click="start('commit',current)">保存新版本</button>
          </div>
        </template>
        <p v-else>快照不可用。请连接来源所在磁盘，当前展示版保持不变。</p>
        <details><summary>来源</summary><p>{{current.source}}</p></details>
        <button class="muted" @click="retire(current)">取消精选</button>
      </aside>
    </div>
    <footer>
      <small>{{assets.length}} 份资产 · {{local?'原型本地保存':'仅本次试用'}}</small>
      <small class="hint">{{editing?'拖到分支内或资产前，点按可命名、排序':gallery?'单击看版本，双击看展示版':'点目录展开 · 拖动平移 · 滚轮缩放'}}</small>
      <div v-if="tree&&!gallery" class="actions">
        <select v-model="previewSeason" aria-label="四季预览">
          <option value="">随日期 · {{today.name}}</option>
          <option v-for="s in seasons" :key="s" :value="s">{{s}}季</option>
        </select>
        <button aria-label="缩小" data-tooltip="缩小" @click="tree.scaleBy(.86)">−</button>
        <button data-tooltip="适应窗口" @click="tree.fit()">{{Math.round(tree.zoom*100)}}%</button>
        <button aria-label="放大" data-tooltip="放大" @click="tree.scaleBy(1/.86)"><IconSvg name="plus" :size="16"/></button>
      </div>
    </footer>
    <dialog ref="dialogRef" aria-labelledby="dialog-title" @close="mode='';formError='';readId++;loading=false;if(editing)selected=''">
      <template v-if="mode==='preview'">
        <h2 id="dialog-title">{{previewTitle}}</h2>
        <img v-if="previewImage" :src="previewBody" :alt="previewTitle">
        <textarea v-else readonly :value="previewBody" rows="10"/>
        <p v-if="formError">{{formError}}</p><button @click="mode=''">关闭</button>
      </template>
      <form v-else-if="mode" @submit.prevent="save">
        <h2 id="dialog-title">{{mode==='first'?'设为资产':mode==='arrange'?'编排位置':'保存新版本'}}</h2>
        <template v-if="mode==='first'">
          <label v-if="archive.length">保留的记录<select v-model="candidate"><option value="">新内容</option><option v-for="a in archive" :key="a.id" :value="a.id">{{a.name}} · {{a.versions?.length}} 版</option></select></label>
          <label v-if="!candidate">从资料选择，或直接填写内容<input type="file" accept=".txt,.md,.jpg,.jpeg,.png,.webp" @change="readFile"><small>TXT、MD ≤ 256 KB · PNG、JPEG、WebP ≤ 1 MB</small></label>
        </template>
        <template v-if="!candidate">
          <label v-if="mode!=='commit'">名称<input v-model="name" autofocus maxlength="80" placeholder="例如，组会图表检查流程"></label>
          <p v-else>{{name}} · 从最新 V{{current?.versions?.length}} 继续修改</p>
          <label v-if="mode==='commit'&&imageDraft">选择修订后的图片<input type="file" accept=".jpg,.jpeg,.png,.webp" @change="readFile"></label>
          <p v-if="loading" role="status">正在读取文件…</p>
          <img v-else-if="imageDraft&&mode!=='arrange'" :src="body" alt="准备保存的图片">
          <label v-else-if="mode!=='arrange'">内容<textarea v-model="body" :rows="mode==='commit'?7:3" placeholder="写下下次能直接使用的内容"/></label>
          <label v-if="mode==='first'">下次什么时候用（选填）<input v-model="usage" maxlength="120"></label>
          <label v-if="mode==='commit'">这次改进了什么（选填）<input v-model="note" maxlength="120"></label>
          <div v-else class="pair">
            <label>挂到<select v-model="parent" @change="order=''"><option value="">主干</option><option v-for="b in candidates" :key="b.id" :value="b.id">{{path(b.id).map(n=>n.name).join(' / ')}}</option></select></label>
            <label>在此新建分支（选填）<input v-model="newBranch" maxlength="36"></label>
          </div>
          <label v-if="mode==='arrange'&&!newBranch.trim()&&siblings.length">顺序<select v-model="order"><option value="">放在末尾</option><option v-for="s in siblings" :key="s.id" :value="s.id">放在「{{s.name}}」之前</option></select></label>
        </template>
        <p v-if="formError" role="alert">{{formError}}</p>
        <div class="actions">
          <button type="button" @click="mode=''">取消</button>
          <button type="submit" :disabled="loading" class="primary">{{candidate?'恢复精选':mode==='arrange'?'完成编排':mode==='first'?'保存为 V1':'提交 V'+((current?.versions?.length??0)+1)}}</button>
        </div>
      </form>
    </dialog>
    <IconTooltipHost/>
  </main>
</template>
<style>
*{box-sizing:border-box}
:root{--ds-cursor-interactive:pointer}
body{margin:0;font:13px/1.5 var(--font-sans,-apple-system,BlinkMacSystemFont,"PingFang SC",sans-serif)}
.lab{--ink:var(--ds-foreground-primary);--dim:var(--ds-foreground-secondary);--paper:var(--ds-background-primary);--line:var(--ds-border-subtle);--soft:var(--ds-background-secondary);--leaf:var(--ds-green-foreground);height:var(--lab-height,596px);color:var(--ink);font-size:13px;display:flex;flex-direction:column;position:relative}
button,input,select,textarea{font:inherit;color:inherit;min-width:0;border:0;background:transparent;padding:0}
button,.actions,.row,.query,header,footer,.work,.pair{display:flex;align-items:center;gap:8px}
button{white-space:nowrap;justify-content:center;cursor:pointer}
button:focus-visible,input:focus-visible,textarea:focus-visible,select:focus-visible{outline:2px solid var(--ds-accent);outline-offset:2px}
.lab :is(header,footer,aside,dialog,.empty) button{border-radius:8px;min-height:32px;padding:4px 8px;font-weight:500}
.lab :is(header,footer,aside,dialog,.empty) button:hover{background:var(--ds-surface-secondary)}
.lab :is(header,aside,dialog,.empty) button.primary{background:var(--ink);color:var(--paper);padding:4px 12px}
button.primary:hover{opacity:.83}
small,.muted,summary,p{font-size:12px;color:var(--dim);font-weight:400}
small{white-space:nowrap}
header,footer,.row{justify-content:space-between}
header{padding:8px 0;border-bottom:1px solid var(--line)}
.switch small{border-left:1px solid var(--line);padding-left:8px}
.space,.query{flex:1}
.query{border-radius:8px;background:var(--soft);padding:4px 12px;max-width:320px;min-width:60px;color:var(--dim);margin-left:auto}
.query input{flex:1;line-height:24px;color:var(--ink)}
.work{position:relative;flex:1;min-height:0;align-items:stretch;gap:0;background:var(--paper);overflow:hidden}
.stage{display:flex;flex:1;position:relative;min-width:0}
footer{border-top:1px solid var(--line);padding:4px 8px;min-height:40px}
footer button{color:var(--dim);font-variant-numeric:tabular-nums}
footer .actions{gap:0}
footer select{font-size:12px;color:var(--dim);cursor:pointer;margin-right:8px}
@media(max-width:700px){footer .hint{display:none}}
[role=status]{position:absolute;top:56px;align-self:center;background:var(--paper);border:1px solid var(--line);box-shadow:var(--ds-shadow-sm);border-radius:16px;z-index:5;padding:4px 16px;font-size:12px;pointer-events:none}
.empty{margin:auto;text-align:center;color:var(--dim)}
.empty h2{color:var(--ink)}
.empty button{margin:20px auto}
h2{font-size:18px;letter-spacing:-.02em;margin:8px 0;overflow-wrap:anywhere}
p{line-height:1.65;margin:4px 0 12px;overflow-wrap:anywhere}
aside{width:328px;overflow:auto;padding:20px;border-left:1px solid var(--line);background:var(--paper)}
aside .row{margin-top:16px}
.film{display:flex;gap:4px;padding:8px 2px;overflow:auto;scroll-snap-type:x proximity}
.lab aside .film button{flex-direction:column;align-items:start;flex:none;gap:4px;width:92px;scroll-snap-align:start;background:var(--soft);font-size:12px;text-align:left;align-self:stretch;justify-content:start;padding:8px;white-space:normal;overflow-wrap:anywhere}
.film em{font-size:10px;font-style:normal;color:var(--leaf)}
.lab button[aria-pressed=true],.grid button.active{box-shadow:inset 0 0 0 1px var(--leaf);color:var(--leaf)}
pre,.snippet{font:inherit;line-height:1.9;white-space:pre-wrap;overflow-wrap:anywhere;background:var(--soft);padding:12px;border-radius:8px;margin:8px 0}
aside .actions{flex-wrap:wrap;margin:8px 0}
aside .actions button{background:var(--soft)}
details{border-top:1px solid var(--line);margin-top:16px;padding:12px 8px 4px}
summary{cursor:pointer}
.gallery{position:absolute;inset:0;overflow:auto;background:var(--paper);padding:16px}
.grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(min(140px,100%),1fr));gap:12px}
.grid button{display:grid;gap:4px;text-align:left;padding:8px;grid-template-columns:100%;border-radius:12px;content-visibility:auto;contain-intrinsic-size:auto 116px}
.grid button:hover{background:var(--soft)}
.strip,.snippet{display:flex;height:72px;overflow:hidden;border-radius:8px}
.strip i{flex:1}
.caption{display:flex;justify-content:space-between;gap:4px;white-space:normal;overflow-wrap:anywhere}
dialog{background:var(--paper);color:var(--ink);width:min(440px,94%);max-height:94%;padding:20px;border:1px solid var(--line);border-radius:20px;box-shadow:var(--ds-shadow-lg);overflow:auto}
dialog label small{display:block;white-space:normal;margin-top:4px}
.lab img{display:block;width:100%;max-height:260px;object-fit:contain;background:var(--soft);border-radius:8px}
.lab .grid img{height:72px}
.lab .film img,.film .strip{height:48px;width:100%}
dialog img{margin-bottom:12px}
.lab dialog:has(>img){width:min(720px,94%)}
.lab dialog>img{max-height:440px}
dialog::backdrop{background:rgba(24,27,20,.2);backdrop-filter:blur(4px)}
dialog h2{margin:0 0 12px}
dialog label{display:block;margin-bottom:12px;flex:1;min-width:0;color:var(--dim);font-size:12px}
dialog :is(input,textarea,select){display:block;width:100%;margin-top:4px;padding:8px;border:1px solid var(--line);border-radius:8px;color:var(--ink);background:var(--soft);font-size:13px;resize:vertical}
dialog .actions{justify-content:flex-end}
[role=alert]{color:var(--ds-danger-foreground)}
@media(min-width:900px){header,footer{padding-inline:16px}aside{width:356px;padding:24px}.lab aside .film button{width:98px}}
@media(max-width:640px){.switch small,.hint,header button .icon-svg{display:none}header{gap:0}.lab header button{padding:4px}.lab header button.primary{padding:4px 8px}.query{margin:0 4px;padding:4px}.work{flex-direction:column}.stage{min-height:0}aside{width:100%;max-height:59%;padding:12px;border-top:1px solid var(--line);border-left:none}aside h2{font-size:16px}.film{padding:4px 0}aside .row{margin-top:4px}}
@media(prefers-reduced-motion:no-preference){html:not([data-motion-paused=true]) :is(aside,.gallery,dialog[open]){animation:enter .2s ease-out} @keyframes enter{from{opacity:0;transform:translateY(8px)}}}
</style>
