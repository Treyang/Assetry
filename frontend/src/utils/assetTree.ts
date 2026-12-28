// 树只接收已选内容及其逻辑分组。归属和文件路径互相独立。
export interface Slice { body: string; note: string; date: string }
export interface TreeItem {
  id: string
  parent: string
  name: string
  kind: 'branch' | 'note' | 'palette' | 'slides' | 'code' | 'image' | 'gallery'
  versions?: Slice[]
  usage?: string
  pin?: number
  retired?: boolean
  offline?: boolean
  source?: string
}
export interface Twig extends TreeItem { x: number; y: number; depth: number; count: number; more?: boolean; pages: number }

export function displayVersion(item: TreeItem) {
  return item.versions?.[(item.pin ?? item.versions.length) - 1]
}

export function commitVersion(item: TreeItem, body: string, note: string, date: string): TreeItem {
  if (!body.trim() || item.kind === 'branch' || item.offline) throw new Error('当前内容无法保存，请检查内容或来源。')
  return { ...item, retired: false, versions: [...(item.versions ?? []), { body, note: note.trim(), date }] }
}

export function moveNode(rows: TreeItem[], id: string, parent: string, before = '') {
  const byId = new Map(rows.map(row => [row.id, row]))
  const node = byId.get(id)
  if (!node || id === before || (before && byId.get(before)?.parent !== parent)) return rows
  for (let p = parent; p;) {
    const branch = byId.get(p)
    if (id === p || branch?.kind !== 'branch') return rows
    p = branch.parent
  }
  const next = rows.filter(x => x.id !== id)
  next.splice(before ? next.findIndex(x => x.id === before) : next.length, 0, { ...node, parent })
  return next
}

function indexTree(rows: TreeItem[]) {
  const index = new Map<string, TreeItem[]>()
  for (const item of rows) {
    if (item.retired || (item.kind !== 'branch' && !item.versions?.length)) continue
    const group = index.get(item.parent)
    if (group) group.push(item)
    else index.set(item.parent, [item])
  }
  return index
}

export function listAssets(rows: TreeItem[], parent = '') {
  const index = indexTree(rows)
  const assets: TreeItem[] = []
  function collect(id: string) {
    for (const it of index.get(id) ?? []) {
      if (it.kind === 'branch') collect(it.id)
      else assets.push(it)
    }
  }
  collect(parent)
  return assets
}

export const seasons = ['春','夏','秋','冬'] as const
export type Season = typeof seasons[number]
export function treeSeason(date: Date) {
  const month=date.getMonth(), year=date.getFullYear()
  const fraction=(date.getDate()-1)/new Date(year,month+1,0).getDate()
  const offset=(month+10)%12
  return { name:seasons[Math.floor(offset/3)], progress:(offset%3+fraction)/3 }
}

type Camera={x:number;y:number;zoom:number}

export function scaleCamera(view:Camera,x:number,y:number,factor:number):Camera {
  const zoom=Math.min(2,Math.max(.4,view.zoom*factor))
  const ratio=zoom/view.zoom
  return {zoom,x:x-(x-view.x)*ratio,y:y-(y-view.y)*ratio}
}

// 鼠标通常按行或整格发送，触控板则连续发送小数像素。限制单次跨度，连续滚动仍可累加。
export function wheelCamera(view:Camera,x:number,y:number,delta:number,mode:number):Camera {
  const pixels=delta*(mode===1?32:mode===2?120:1)
  return scaleCamera(view,x,y,Math.exp(Math.max(-.22,Math.min(.22,-pixels*.0018))))
}

// 收枝途中再次展开时保留原锚点，避免每次把未走完的距离累加到镜头上。
export function createBranchTrail(){
  type Step={id:string;from:Camera}
  const steps:Step[]=[]
  let returning:Step|undefined
  return {
    open(id:string,current:Camera){
      const from=returning?.id===id?returning.from:current
      returning=undefined
      steps.push({id,from})
      return from
    },
    close(id:string,visible:{has:(key:string)=>boolean}){
      const index=steps.findIndex(step=>step.id===id)
      returning=undefined
      if(index<0) return
      // 保留后来展开且仍可见的兄弟目录，丢弃被一起收回的后代。
      if(steps.slice(index+1).every(step=>!visible.has(step.id))) returning=steps[index]
      for(let i=steps.length-1;i>=index;i--){
        if(i===index||!visible.has(steps[i].id)) steps.splice(i,1)
      }
      return returning?.from
    },
    finish(){returning=undefined},
    clear(){steps.length=0;returning=undefined}
  }
}

// 新梢已在视野时只跟一小段。靠边才补足文字所需余量，尽量同时看见母枝与新梢。
export function branchCamera(view:Camera, children:Twig[], w:number, h:number, parent?:Twig) {
  if(!children.length) return {...view}
  const end=Math.max(...children.map(n=>n.x))
  const first=Math.min(...children.map(n=>n.y)), last=Math.max(...children.map(n=>n.y))
  const origin=parent ? view.x+parent.x*view.zoom : w
  const room=Math.max(6,origin-60)
  // 大倍率下只在平移无法兼顾父子时退远。缩放围绕点击位置，屏幕上的母枝不会倒退。
  const limit=Math.min(room,w*.36)
  const z=parent ? Math.min(view.zoom,Math.max(.4,Math.min(
    (w-92-origin+limit)/Math.max(1,end-parent.x),(h-128)/Math.max(1,last-first)
  ))) : view.zoom
  const x=view.x+(parent?.x??0)*(view.zoom-z), y=view.y+(parent?.y??0)*(view.zoom-z)
  const right=end*z+x,top=first*z+y,bottom=last*z+y
  const pressure=Math.min(1,Math.max(0,(right/w-.76)*5))
  const lead=Math.min(room, w*(.135+.095*pressure), (106+54*pressure)*z)
  const travel=Math.max(lead,right-w+92)
  const center=(top+bottom)/2
  const drift=(h*.46-center)*.24
  const low=48-top, high=h-80-bottom
  const vertical=low>high ? h/2-16-center : Math.max(low,Math.min(high,drift))
  return {x:x-travel,y:y+vertical,zoom:z}
}

// 起步和减速用余弦曲线，中段匀速，避免长距离移动在中点猛然加速。
export function glide(t:number) {
  const ramp=.32
  const rise=(p:number)=>(p-ramp/Math.PI*Math.sin(Math.PI*p/ramp))/(2*(1-ramp))
  if(t<=0 || t>=1) return t<=0?0:1
  if(t<ramp) return rise(t)
  if(t>1-ramp) return 1-rise(1-t)
  return (t-ramp/2)/(1-ramp)
}
// 仅展开当前页。目录始终可翻页，直接资产只取预览，画廊仍按完整子树计数。
export function treeLayout(rows: TreeItem[], opened: Set<string>, previous: Twig[] = [], pages=new Map<string,number>()): Twig[] {
  const index=indexTree(rows), counts=new Map<string,number>()
  function count(parent:string):number {
    const total=(index.get(parent)??[]).reduce((n,x)=>n+(x.kind==='branch'?count(x.id):1),0)
    counts.set(parent,total)
    return total
  }
  count('')
  // 先为目录预留叶节点的纵向空间。各页共用同一块空间，开合顺序不影响其他分支。
  const groups=new Map<string,TreeItem[]>(), spans=new Map<string,number>()
  function measure(parent:string):number {
    const group=(index.get(parent)??[]).filter(n=>counts.get(n.id)!==0)
    const folders=group.filter(n=>n.kind==='branch').length
    const limit=group.length>3 ? 2-folders%3 : 3
    let files=0, span=0, page=0
    const list=group.filter(n=>n.kind==='branch'||++files<=limit)
    if(files>limit) list.push({id:'~'+parent,parent,kind:'gallery',name:'查看全部'})
    groups.set(parent,list)
    for(const [i,item] of list.entries()){
      if(i%3===0) page=0
      page+=item.kind==='branch'?measure(item.id):88
      span=Math.max(span,page)
    }
    spans.set(parent,span)
    return span
  }
  measure('')
  const result: Twig[]=[]
  const old=new Map(previous.map(n=>[n.id,n]))
  function visit(parent:string, depth:number, x:number, y:number, center:number) {
    const list=groups.get(parent)??[]
    if(!list.length) return
    const total=Math.ceil(list.length/3)
    const start=((pages.get(parent)??0)%total)*3
    const slice=list.slice(start,start+3)
    const span=(item:TreeItem)=>spans.get(item.id)??88
    const sizes=slice.map(span)
    const slots=slice.length===2 ? [[222,-55],[364,17]] : [[222,-43],[600,-28],[364,11]]
    const reach=[214,268,232]
    let top=center-sizes.reduce((a,b)=>a+b,0)/2
    const centers=sizes.map(size=>{
      top+=size
      return top-size/2
    })
    if(!depth){
      // 首层在主枝上、末端和下方各留一片空间，缺少相邻目录时仍然避开主枝。
      const middle=slice.length===3
      const axis=middle?Math.max(-28,Math.min(44,(sizes[0]-sizes[2])/2)):0
      const half=middle?sizes[1]/2:0
      centers[0]=Math.min(-68,axis-half)-sizes[0]/2
      if(middle) centers[1]=axis
      if(slice.length>1) centers[slice.length-1]=Math.max(64,axis+half)+sizes[slice.length-1]/2
    } else if(slice.length===3){
      // 陡斜时同步延伸三梢，确保中间那根始终最远，两根侧枝从不同侧分出。
      const outer=Math.max(232,Math.abs(centers[0]-y)*1.4,Math.abs(centers[2]-y)*1.4)
      reach[0]=outer-18
      reach[1]=Math.max(268,outer+6)
      reach[2]=Math.max(232,outer-18)
    } else if(slice.length===2 && center>y){
      // 往下长的双枝让上梢伸得更远，给它下方的名称留出空间。
      reach[0]=Math.max(278,(centers[1]-y)*1.4+42)
      reach[1]=215
    }
    for(const [i,item] of slice.entries()){
      const mid=centers[i],ty=depth?mid:slots[i][1]
      const length=depth?Math.max(reach[i],Math.abs(ty-y)*1.4):slots[i][0]
      const node:Twig={...item, depth, more:item.kind==='gallery', pages:total,
        count:counts.get(item.kind==='gallery'?parent:item.id)??1,
        x:x+length, y:old.get(item.id)?.y??ty}
      result.push(node)
      if(item.kind==='branch' && opened.has(item.id)) visit(item.id,depth+1,node.x,node.y,mid)
    }
  }
  visit('',0,0,0,0)
  return result
}
