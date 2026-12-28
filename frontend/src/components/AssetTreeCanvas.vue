<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { branchCamera, createBranchTrail, glide, scaleCamera, treeLayout, wheelCamera, type Season, type TreeItem, type Twig } from '../utils/assetTree.ts'
import { blendFoliage, createBreeze, createTreeRoutes, displayTree, type Climate, foliage, grain, paintTree, type Pose } from '../utils/treePaint.ts'
import IconSvg from './IconSvg.vue'

const props = defineProps<{ season:{name:Season;progress:number}; rows: TreeItem[]; editing: boolean; selected: string; opened: Set<string>; startExpanded?: boolean }>()
const emit = defineEmits<{
  pick: [item: TreeItem]; preview: [item: TreeItem]; toggle: [id: string]; gallery: [parent: string]
  move: [id: string, parent: string, before: string]; blank: []
}>()
const surface = ref<HTMLElement>(), canvas = ref<HTMLCanvasElement>()
const pages=ref(new Map<string,number>())
const sprouts=new Map<string,HTMLElement>()
const sideBuds:{id:string;x:number;y:number}[]=[]
const season=computed(()=>foliage(props.season.name,props.season.progress))
const cues={春:'轻摇新芽',夏:'轻摇枝叶',秋:'轻触落叶',冬:'抖落积雪'}
const pageEnds=computed(()=>visible.value.filter((n,i,all)=>n.pages>1 && !all.slice(i+1).some(x=>x.parent===n.parent)))
let structure = ''
const layout = computed<Twig[]>((previous) => {
  const key=JSON.stringify(props.rows.map(n=>[n.id,n.parent,n.retired]))
  const result=treeLayout(props.rows,props.opened,key===structure ? previous : undefined,pages.value)
  structure=key
  return result
})
const width = ref(0), height = ref(0), zoom = ref(1)
const view = { x: 0, y: 0 }
let action=''
const trail=createBranchTrail()
function toggle(id:string) {
  action=id
  emit('toggle',id)
}
function changePage(n:Twig) {
  trail.clear()
  pages.value.set(n.parent,((pages.value.get(n.parent)??0)+1)%n.pages)
}
const visible = ref<Pose[]>([])
const buttons = new Map<string, HTMLElement>()
let scene:Pose[]=[], frame=0, mounted=false
let ro:ResizeObserver, theme:MutationObserver
const cap=(n:number)=>Math.max(0,Math.min(n,1))
function reduced() {
  return matchMedia('(prefers-reduced-motion: reduce)').matches || document.documentElement.dataset.motionPaused === 'true'
}

// 相机、分枝和季节共用一次帧调度。手动接管只停镜头，余下的嫩枝仍然会长完。
type Animation=(now:number,instant:boolean)=>boolean
let growth:Animation|undefined, flight:Animation|undefined
const breeze=createBreeze()
const routes=createTreeRoutes()
const accents=new Map<string,number>()
const pulses=new Map<string,number>()
let hover='', focusPath=''
let climate=season.value, weatherStart=-Infinity
const climates=new Map<string,Climate>()
function requestDraw(){
  if(mounted && !frame) frame=requestAnimationFrame(tick)
}
function tick(now:number){
  frame=0
  const instant=reduced()
  if(growth?.(now,instant)) growth=undefined
  if(flight?.(now,instant)) stopFollow()
  if(draw(now,instant)||growth||flight) requestDraw()
}
let targetClimate=season.value
watch(season,dest=>{
  const now=performance.now()
  const previous=new Map(scene.map(n=>[n.id,localSeason(n.id,now)]))
  climate=localSeason('',now)
  climates.clear()
  for(const [id,c] of previous) climates.set(id,c)
  targetClimate=dest
  weatherStart=now
  requestDraw()
},{flush:'sync'})
function localSeason(id:string,now:number) {
  const delay=id?grain(id)%286:0
  const t=(now-weatherStart-delay)/1120
  if(t>=1) return targetClimate
  return blendFoliage(climates.get(id)??climate,targetClimate,t)
}
function touch(id:string,e:MouseEvent) {
  if((moved&&e.detail)||reduced()) return
  pulses.set(id,performance.now())
  requestDraw()
}
function pointAt(id:string) {
  hover=id
  requestDraw()
}
watch(()=>props.selected,requestDraw)
function place(n:Pose,x:number,y:number,amount:number){
  const el=sprouts.get(n.id)
  if(!el) return
  const z=zoom.value
  el.style.transform='translate3d('+(x*z+view.x)+'px,'+(y*z+view.y)+'px,0) translate(-50%,-50%) scale('+Math.max(.86,z)+')'
  el.tabIndex=amount>.8?0:-1
  el.style.opacity=String(amount)
  el.style.pointerEvents=amount>.8?'':'none'
}
let lastTime=0
function draw(now=performance.now(),instant=reduced()) {
  const ctx=canvas.value?.getContext('2d')
  if(!ctx || !mounted) return false
  const elapsed=Math.min(40,Math.max(1,now-lastTime))
  lastTime=now
  const scale=Math.min(2,devicePixelRatio||1)
  ctx.setTransform(scale,0,0,scale,0,0)
  ctx.clearRect(0,0,width.value,height.value)
  ctx.translate(view.x,view.y);ctx.scale(zoom.value,zoom.value)
  if(instant) {weatherStart=-Infinity; pulses.clear(); breeze.clear()}
  const windy=breeze.active(now)
  let active=windy||now-weatherStart<1420
  const route=new Set<string>()
  const target=hover||props.selected||focusPath
  let node=scene.find(n=>n.id===target)
  while(node&&!route.has(node.id)){
    route.add(node.id)
    const parent=node.parent
    node=scene.find(n=>n.id===parent)
  }
  const approach=(a:number,b:number)=>{
    if(instant||Math.abs(a-b)<.003) return b
    active=true
    return a+(b-a)*(1-Math.exp(-elapsed/86))
  }
  for(const n of scene) {
    const related=route.has(n.id)||n.parent===target||!route.size
    accents.set(n.id,approach(accents.get(n.id)??1,related?1:(hover||props.selected) ? .66:.82))
  }
  function effect(id:string) {
    const v=accents.get(id)
    const local=localSeason(id,now)
    const age=Math.max(0,now-(pulses.get(id)??-Infinity))
    const auto=(now-weatherStart-grain(id)%286-480)/1030
    let swing=0,shed=0
    if(age<1280){
      swing=Math.sin(age*.020)*Math.exp(-age*.0036)
      shed=cap((age-90)/1120)
      active=true
    } else {
      pulses.delete(id)
      if(targetClimate.amber>.6&&auto>0&&auto<1&&grain(id)%3!==1){shed=auto;active=true}
    }
    return {climate:local,swing,shed,emphasis:v??1}
  }
  sideBuds.length=0
  const displayed=displayTree(scene,zoom.value)
  paintTree(ctx,displayed,document.documentElement.dataset.theme==='dark',effect,place,
    (id,p)=>sideBuds.push({id,...p}),windy?(x,y)=>breeze.at(x,y,now):undefined,routes(scene,displayed))
  for (const n of displayed) {
    const btn=buttons.get(n.id)
    if(!btn) continue
    const reveal=n.depth ? .78 : n.x<300 ? .55 : n.x<480 ? .68 : .78
    const z=zoom.value,a=glide((n.growth-reveal)/(1-reveal))
    const emphasis=accents.get(n.id)??1
    btn.style.transform='translate3d('+(n.x*z+view.x)+'px,'+(n.y*z+view.y+6-5*(1-a))+'px,0) translateX(-50%) scale('+(Math.max(.78,Math.min(1.1,z))*(.94+.06*a))+')'
    btn.tabIndex=a>.55?0:-1
    btn.style.opacity=String(a*(.48+.52*emphasis))
    btn.style.pointerEvents=a>.55?'':'none'
  }
  return active
}
function snapshot(){
  stopFollow()
  return {...view,zoom:zoom.value}
}
function restore(position:ReturnType<typeof snapshot>){
  resize()
  zoom.value=position.zoom
  pan(position.x,position.y,false)
}
let wheelTarget:number|undefined
function stopFollow() { flight=undefined;wheelTarget=undefined;trail.finish() }
function pan(x:number,y:number,animate=true,duration=440,toZoom=zoom.value) {
  wheelTarget=undefined
  const ox=view.x,oy=view.y,oz=zoom.value,start=performance.now()
  if(!animate||reduced()){
    stopFollow()
    view.x=x;view.y=y;zoom.value=toZoom
    requestDraw()
    return
  }
  flight=(now,instant)=>{
    const t=instant?1:cap((now-start)/duration)
    const u=glide(t)
    view.x=ox+(x-ox)*u
    view.y=oy+(y-oy)*u
    zoom.value=oz+(toZoom-oz)*u
    return t===1
  }
  requestDraw()
}
function fit(animate=true) {
  trail.clear()
  focusPath=''
  const nodes=layout.value
  const right=Math.max(220,...nodes.map(n=>n.x))
  const first=Math.min(0,...nodes.map(n=>n.y)),last=Math.max(0,...nodes.map(n=>n.y))
  const z=Math.max(.4,Math.min(1.12,(width.value-104)/right,(height.value-128)/(last-first||1)))
  pan(Math.max(0,(width.value-right*z-20)*.32),(height.value-(first+last)*z)/2-16,animate,560,z)
}
function follow(nodes: Twig[]) {
  if (!nodes.length) return
  const z=zoom.value,w=width.value,h=height.value
  let x=view.x, y=view.y
  const right=Math.max(...nodes.map(n=>n.x))*z
  const left=Math.min(...nodes.map(n=>n.x))*z
  const bottom=Math.max(...nodes.map(n=>n.y))*z
  const top=Math.min(...nodes.map(n=>n.y))*z
  if (right+x>w-100) x=w-100-right
  if (left+x<84) x=84-left
  if (bottom+y>h-76) y=h-76-bottom
  if (top+y<32) y=32-top
  if (x!==view.x||y!==view.y) pan(x,y)
}
function locate(id:string) {
  const parent=props.rows.find(r=>r.id===id)?.parent
  const node=layout.value.find(n=>n.id===id) ?? layout.value.find(n=>n.more && n.parent===parent)
  if (node) follow([node])
}
function transition(initial=false) {
  if (!mounted) return
  const clicked=action
  action=''
  const old=new Map(scene.map(n=>[n.id,n])), next=new Map(layout.value.map(n=>[n.id,n]))
  if(!initial && !clicked && scene.length===next.size && scene.every(n=>{
    const dest=next.get(n.id)
    return n.growth===1 && dest?.x===n.x && dest.y===n.y && dest.parent===n.parent
  })){
    scene=layout.value.map(node=>({...node,growth:1}))
    visible.value=scene
    return
  }
  const added = layout.value.filter(n=>!old.has(n.id))
  const order = new Map(added.map((n,i)=>[n.id,i]))
  const removed = scene.filter(n=>!next.has(n.id))
  const target=[...layout.value,...removed]
  const deepest=Math.max(0,...removed.map(n=>n.depth))
  const removeLevels=deepest-Math.min(...removed.map(n=>n.depth))+1
  const firstDepth=Math.min(...added.map(n=>n.depth))
  const levels=Math.max(1,...added.map(n=>n.depth-firstDepth+1))
  const start=performance.now()
  const expanding=clicked && props.opened.has(clicked)
  let duration=initial?1150:expanding?828:removed.length?584:740
  visible.value=target.map(n=>({...n,growth:0}))
  if(clicked){
    const from={...view,zoom:zoom.value}, children=layout.value.filter(n=>n.parent===clicked)
    let to:typeof from|undefined
    if(children.length){
      const anchor=trail.open(clicked,from)
      to=branchCamera(anchor,children,width.value,height.value,next.get(clicked))
      focusPath=clicked
    } else {
      to=trail.close(clicked,next)
      focusPath=next.get(clicked)?.parent??''
    }
    if(to){
      const anchor=next.get(clicked), dz=to.zoom-from.zoom
      const distance=Math.hypot(to.x-from.x+(anchor?.x??0)*dz,to.y-from.y+(anchor?.y??0)*dz)
      duration=Math.max(duration,Math.min(1160,354+distance*1.32))
      pan(to.x,to.y,true,duration,to.zoom)
    } else stopFollow()
  } else if(!initial && added.length) { trail.clear(); follow(added) }
  growth=(now,instant)=>{
    const t=instant||(initial&&props.startExpanded)?1:cap((now-start)/duration)
    scene=target.map(node=>{
      const prev=old.get(node.id), leaving=!next.has(node.id)
      const stagger=Math.min(.19,(order.get(node.id)??0)*.062)
      const p=leaving ? cap(t*removeLevels-(deepest-node.depth))
        :prev ? t : cap((t*levels-(node.depth-firstDepth)-stagger)/(1-stagger))
      const progress=prev?.growth??0
      return {...node,x:node.x+((prev?.x??node.x)-node.x)*(1-glide(t)),y:node.y+((prev?.y??node.y)-node.y)*(1-glide(t)),
        growth:progress+((leaving?0:1)-progress)*glide(p)}
    })
    if(t===1){
      scene=scene.filter(n=>next.has(n.id))
      visible.value=scene
      for(const n of removed){accents.delete(n.id);pulses.delete(n.id)}
      if(!next.has(hover)) pointAt('')
    }
    return t===1
  }
  requestDraw()
}
watch(layout,()=>transition(),{flush:'post'})
function scaleBy(factor:number,x=width.value/2,y=height.value/2,animate=true){
  trail.clear()
  const dest=scaleCamera({...view,zoom:zoom.value},x,y,factor)
  pan(dest.x,dest.y,animate,260,dest.zoom)
}
function wheel(e:WheelEvent) {
  breeze.leave()
  if(drag) return
  trail.clear()
  const rect=surface.value!.getBoundingClientRect()
  const x=e.clientX-rect.left,y=e.clientY-rect.top
  if(e.ctrlKey || e.metaKey) return scaleBy(Math.exp(-e.deltaY*.01),x,y,false)
  if(Math.abs(e.deltaX)>Math.abs(e.deltaY)) return pan(view.x-e.deltaX,view.y-e.deltaY,false)
  if(!e.deltaY) return
  const origin=zoom.value
  const goal=wheelCamera({...view,zoom:wheelTarget??origin},x,y,e.deltaY,e.deltaMode).zoom
  stopFollow()
  if(reduced() || goal===origin) return scaleBy(goal/origin,x,y,false)
  // 每次从已显示的画面起步，未走完的滚动量只计入目标倍率，不排队播放。
  wheelTarget=goal
  const start=performance.now(),from={...view,zoom:origin}
  flight=(now,instant)=>{
    const t=instant?1:cap((now-start)/145)
    const z=goal+(origin-goal)*(1-t)**3
    const next=scaleCamera(from,x,y,z/origin)
    view.x=next.x;view.y=next.y;zoom.value=next.zoom
    return t===1
  }
  requestDraw()
}
const dragId=ref(''), over=ref(''), ghost=ref({x:0,y:0})
let drag: { x:number;y:number;ox:number;oy:number;id:string;pointer:number }|undefined
let moved=false
function worldPointer(e:PointerEvent){
  const rect=surface.value!.getBoundingClientRect()
  return {x:(e.clientX-rect.left-view.x)/zoom.value,y:(e.clientY-rect.top-view.y)/zoom.value}
}
function budAt(e:PointerEvent,point=worldPointer(e)){
  if((e.target as HTMLElement).closest('button')) return
  return sideBuds.find(p=>Math.hypot(point.x-p.x,point.y-p.y)<Math.max(12/zoom.value,15))
}
function leave(){
  breeze.leave()
  surface.value!.style.cursor=''
  if(!moved) drag=undefined
  if(hover) pointAt('')
}
function down(e:PointerEvent){
  breeze.leave()
  if(e.button!==0 || !e.isPrimary) return
  const btn=(e.target as HTMLElement).closest<HTMLElement>('[data-id]')
  moved=false
  if((e.target as HTMLElement).closest('.page')) return
  if(btn && (!props.editing || btn.dataset.id?.startsWith("~"))) return
  if(!(e.target as HTMLElement).closest('.sprout') && !budAt(e)) stopFollow()
  drag={x:e.clientX,y:e.clientY,ox:view.x,oy:view.y,id:btn?.dataset.id??'',pointer:e.pointerId}
}
function move(e:PointerEvent){
  if(!drag){
    const p=worldPointer(e)
    surface.value!.style.cursor=budAt(e,p)?'pointer':''
    if(!e.buttons && e.pointerType!=='touch' && !reduced() &&
      breeze.move(p.x,p.y,zoom.value,performance.now(),sideBuds)) requestDraw()
    return
  }
  if(drag.pointer!==e.pointerId) return
  const dx=e.clientX-drag.x,dy=e.clientY-drag.y
  if(!moved && Math.hypot(dx,dy)<5) return
  trail.clear()
  moved=true
  if(!surface.value!.hasPointerCapture(e.pointerId)) surface.value!.setPointerCapture(e.pointerId)
  if(!drag.id){ pan(drag.ox+dx,drag.oy+dy,false); return }
  const rect=surface.value!.getBoundingClientRect()
  ghost.value={x:e.clientX-rect.left,y:e.clientY-rect.top}
  dragId.value=drag.id
  over.value=document.elementFromPoint(e.clientX,e.clientY)?.closest<HTMLElement>('[data-id]')?.dataset.id??''
}
function up(e:PointerEvent){
  if(!drag || drag.pointer!==e.pointerId) return
  if(dragId.value && e.type==='pointerup' && over.value!==drag.id) {
    const dest=scene.find(n=>n.id===over.value)
    if(dest?.kind==='branch') emit('move',drag.id,dest.id,'')
    else if(dest && !dest.more) emit('move',drag.id,dest.parent,dest.id)
    else if(!dest && ghost.value.x<84) emit('move',drag.id,'','')
  } else if(!moved && !drag.id && e.type==='pointerup' && !(e.target as HTMLElement).closest('.sprout')){
    const bud=budAt(e)
    if(bud) touch(bud.id,e)
    else {focusPath='';requestDraw();emit('blank')}
  }
  drag=undefined; dragId.value=''; over.value=''
}
function activate(node:Twig,e:UIEvent){
  if(moved && e.detail) return
  if(node.more) emit('gallery',node.parent)
  else if(node.kind==='branch' && !props.editing) toggle(node.id)
  else emit('pick',node)
}
function preview(node:Twig){
  if(node.more) emit('gallery',node.parent)
  else if(node.kind!=='branch' && !props.editing) emit('preview',node)
}
function resize() {
  const el=surface.value!
  const [w,h]=[el.clientWidth,el.clientHeight]
  if (!w || !h || (width.value===w && height.value===h)) return
  const first=!width.value,dpr=Math.min(2,devicePixelRatio||1)
  view.y+=(h-height.value)/2
  width.value=w;height.value=h
  canvas.value!.width=w*dpr;canvas.value!.height=h*dpr
  if(first) fit(false)
  else if(props.selected) locate(props.selected)
  draw()
}
onMounted(()=>{
  mounted=true;resize();transition(true)
  ro=new ResizeObserver(resize);ro.observe(surface.value!)
  theme=new MutationObserver(requestDraw);theme.observe(document.documentElement,{attributes:true,attributeFilter:['data-theme','data-motion-paused']})
})
onBeforeUnmount(()=>{mounted=false;cancelAnimationFrame(frame);stopFollow();ro.disconnect();theme.disconnect()})
defineExpose({fit,scaleBy,locate,zoom,snapshot,restore})
</script>
<template>
  <div ref="surface" class="wood" :data-season="props.season.name" @wheel.prevent="wheel" @pointerdown="down" @pointermove="move" @pointerup="up" @pointercancel="up" @pointerleave="leave">
    <canvas ref="canvas" aria-hidden="true"/>
    <button v-for="n in visible" :key="'bud-'+n.id" class="sprout" :ref="el=>{if(el) sprouts.set(n.id,el as HTMLElement);else sprouts.delete(n.id)}"
      :aria-label="cues[props.season.name]+' · '+n.name" :data-tooltip="cues[props.season.name]"
      @click="touch(n.id,$event)"/>
    <button v-for="n in visible" :key="n.id" :ref="el=>{ if(el) buttons.set(n.id,el as HTMLElement); else buttons.delete(n.id) }"
      :class="{chosen:selected===n.id,hovered:over===n.id,branch:n.kind==='branch',more:n.more,inline:!n.depth&&n.y<0}"
      :data-id="n.id" :aria-label="n.name" :aria-expanded="n.kind==='branch'?opened.has(n.id):undefined"
      @pointerenter="pointAt(n.id)" @pointerleave="pointAt('')" @click="activate(n,$event)" @dblclick="preview(n)" @keydown.space.prevent="editing?activate(n,$event):n.kind==='branch'?toggle(n.id):preview(n)"
      @focus="($event.target as HTMLElement).matches(':focus-visible') && follow([n])">
      <IconSvg :name="n.kind==='branch'?(opened.has(n.id)?'folder-open':'folder'):n.kind==='image'?'gallery':n.kind" :size="n.kind==='branch'?24:20" disable-motion/>
      <span>{{ n.name }}<small v-if="n.more"> · {{ n.count }}</small><small v-if="n.offline"> · 离线</small></span>
    </button>
    <button v-for="(n,i) in pageEnds" :key="'page-'+n.parent" class="page" :style="{top:(12+i*36)+'px'}" @click="changePage(n)">
      {{rows.find(r=>r.id===n.parent)?.name??'主干'}} · 下一组 {{(pages.get(n.parent)??0)+1}} / {{n.pages}}
    </button>
    <template v-if="dragId"><div class="root-target">主干</div><div class="ghost" :style="{left:ghost.x+'px',top:ghost.y+'px'}">{{ rows.find(x=>x.id===dragId)?.name }}</div></template>
  </div>
</template>
<style scoped>
.wood { position:relative;flex:1;min-width:0;overflow:clip;touch-action:none;cursor:grab;user-select:none }
.wood:active { cursor:grabbing }
canvas { position:absolute;inset:0;width:100%;height:100%;pointer-events:none }
button { position:absolute;top:0;left:0;opacity:0;flex-direction:column;gap:4px;transform-origin:top center;padding:0 4px 4px;color:var(--ds-foreground-secondary);border-radius:var(--ds-radius-xs) }
button[data-id] span:not(.icon-svg) { white-space:nowrap;max-width:156px;text-overflow:ellipsis;overflow:hidden;line-height:20px }
button.inline { flex-direction:row;gap:6px }
button[data-id].inline span:not(.icon-svg) { max-width:84px }
button[data-id] :deep(.icon-svg) { opacity:.57 }
button[data-id] :deep(svg [stroke-width]) { stroke-width:1.4 }
button[data-id]:is(:hover,:focus-visible,[aria-expanded=true],.chosen) :deep(.icon-svg) { opacity:1;color:var(--ds-foreground-primary) }
button[data-id]:hover { color:var(--ds-foreground-primary) }
button.chosen,button.more { color:var(--ds-green-foreground) }
button.chosen span:not(.icon-svg),button.hovered,.ghost,.root-target { background:var(--ds-green-tint);border-radius:var(--ds-radius-xs) }
button.chosen span:not(.icon-svg) { padding:0 8px }
.ghost,.root-target { pointer-events:none;position:absolute;padding:8px 12px;color:var(--ds-green-foreground) }
.root-target { left:4px;top:5%;height:90%;width:76px;display:grid;place-items:center }
.page { opacity:1;left:auto;right:12px;padding:6px 10px;background:var(--ds-surface-secondary) }
.sprout { width:52px;height:48px;border-radius:50%;transform-origin:center;cursor:pointer;padding:0 }
button[data-id] { cursor:pointer }
@media(prefers-reduced-motion:no-preference) { html:not([data-motion-paused=true]) button[data-id] :deep(.icon-svg) { transition:translate .28s ease-out,scale .24s ease-out,color .2s,opacity .18s }html:not([data-motion-paused=true]) button[data-id]:hover :deep(.icon-svg) { translate:0 -2px;scale:1.08 }html:not([data-motion-paused=true]) button[data-id]:active :deep(.icon-svg) { translate:0 1px;scale:.94 } }
</style>
