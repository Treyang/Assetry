// 原型只接内存中的演示库。正式主窗从原入口挂载，保留键盘、指针和交互动效。
import { EMPTY_PREFERENCES } from '../../../frontend/src/api/client.ts'
import { images } from './prints.mjs'

const folders = ['收件箱', '平面设计', '自然观察', '灵感剪贴']
const labels = ['风景', '海报', '植物', '几何', '字体']
const folderIds = [1,1,2,3,1,2,3,2,0,0,1,0]
const labelIds = [[0,1],[1,4],[2],[3],[1,3,4],[0],[3],[2],[],[0],[3],[]]
const platforms = ['Behance','Dribbble'].map((label,i)=>({
  label, id:label.toLowerCase(), hosts:[i?'dribbble.com':'behance.net'], enabled:true, builtin:false
}))
const embedded = document.documentElement.classList.contains('embed')
let prefs = {...EMPTY_PREFERENCES, displayName:'演示资料库', themeMode:'light', gridDensity:embedded?0.1:0.38, primaryHex:'#444444', collectionPlatforms:platforms}
const colors = ['#fb812e','#1b92f4','#24c460','#fb812e','#e62431','#1b92f4','#e62431','#1b92f4','#fcb952','#fb812e','#1b92f4','#5d68ec']
const groups = [...images, ...images.slice(4,8)].map(({name,height,url},i)=>{
  const post=i>=images.length, id=String(i+1), platform=post?platforms[i%2]:null
  const tags=(labelIds[i]??[1]).map(n=>labels[n])
  const title=post?['形状与色彩的节奏','山湖配色参考','重复线条的空间感','植物蓝晒练习'][i-images.length]:name
  const createdAt=new Date(Date.now()-i*86400000).toISOString()
  const cover={id,uid:id,kind:'image',ext:'.svg',title,assetTier:i<3?'asset':'source',mountUid:String(folderIds[i]??''),
    sourceUrl:platform?'https://'+platform.hosts[0]+'/':'',space:post?'collection':'library',pixelWidth:480,pixelHeight:height,
    aspectRatio:480/height,mediaUrl:url,thumbUrl:url,sizeBytes:new Blob([decodeURIComponent(url.split(',')[1])]).size,
    createdAt,updatedAt:createdAt,missing:false,ocrStatus:'none',previewText:post?'收藏夹示例 · '+name:''}
  return {key:id,cover,tags,displayTitle:title,memberCount:1,members:[cover],hasVideo:false,platform:platform?.id}
})
const library = groups.filter(g=>!g.platform)
const mounts = folders.map((name,i)=>({name,uid:String(i),state:'online',kind:i?'folder':'system_inbox',viewMode:'gallery',
  rootPath:'~/演示资料库/'+name,isSystem:!i,capability:'read_write',itemCount:library.filter(g=>g.cover.mountUid===String(i)).length}))
const tags = labels.map(tag=>({tag,count:library.filter(g=>g.tags.includes(tag)).length}))
const counts = {all:library.length,assets:3,collections:groups.length-library.length,untagged:library.filter(g=>!g.tags.length).length}
const nodes = library.slice(0,3).flatMap(({cover:c},i)=>[
  {id:'b'+i,nodeKind:'branch',name:['山川','版式','植物'][i],parentId:''},
  {id:'a'+i,nodeKind:'asset',name:c.title,parentId:'b'+i,itemId:c.id,assetKind:'image',versions:[{versionNum:1,mediaUrl:c.mediaUrl,createdAt:c.createdAt,note:c.title}]}
])
const plugins = ['快捷便签','日记'].map((name,i)=>({name,version:'1.0',source:'builtin',enabled:true,
  id:i?'dev.assetry.diary':'dev.assetry.quicknote',sidebarPages:[{id:'page',title:name,page:'index.html'}]}))
function search(q){
  const list=groups.filter(({cover:c,tags,platform})=>
    (q.scope==='collections'?platform&&(!q.platform||q.platform===platform):!platform)
    && (!q.assetsOnly||c.assetTier==='asset') && (q.scope!=='untagged'||!tags.length)
    && (q.scope!=='mount'||c.mountUid===q.mountUid) && (!q.relPath||tags.includes(q.relPath))
    && (!q.kindGroup||q.kindGroup==='image') && (!q.exts?.length||q.exts.includes(c.ext))
    && (!q.tags?.length||q.tags.every(t=>tags.includes(t)))
    && (!q.colors?.length||q.colors.includes(colors[(Number(c.id)-1)%images.length]))
    && [c.title,...tags].join(' ').toLowerCase().includes(q.query.toLowerCase()))
  if(q.sortBy==='oldest') list.reverse()
  if(q.sortBy==='size_desc') list.sort((a,b)=>b.cover.sizeBytes-a.cover.sizeBytes)
  if(q.sortBy?.startsWith('name')) list.sort((a,b)=>a.cover.title.localeCompare(b.cover.title,'zh')*(q.sortBy==='name_asc'?1:-1))
  return {groups:list,total:list.length,revision:'1',nextOffset:-1,availableExts:[{ext:'.svg',label:'SVG',count:list.length}],topTags:tags}
}
function detail(id){
  const g=groups.find(g=>g.cover.id===id), c=g.cover
  return {...c,tags:g.tags,members:g.members,note:'',sourceLinks:[],derivedLinks:[],ocrText:'',aiSummary:'',postText:c.previewText,
    mountName:folders[+c.mountUid],relativePath:c.title+'.svg',localFilePath:'~/演示资料库/'+c.title+'.svg'}
}
function preview({itemId,action}){
  if(!['quicklook','default'].includes(action)) throw Error('原型仅支持查看样张')
  const dialog=document.createElement('dialog'), img=new Image()
  dialog.className='print'
  img.src=detail(itemId).mediaUrl
  img.alt=detail(itemId).title
  dialog.append(img)
  dialog.onclick=()=>dialog.close()
  dialog.onclose=()=>dialog.remove()
  document.body.append(dialog)
  dialog.showModal()
}
const methods={
  GetBootstrap:()=>({hubDataDir:'~/演示资料库',mounts,tags,counts,isReadOnly:false,canUndoDelete:false}),
  Search:search, GetItem:detail, OpenItem:preview,
  ListTreeNodes:uid=>labels.flatMap(name=>{
    const n=library.filter(g=>g.cover.mountUid===uid&&g.tags.includes(name)).length
    return n?[{name,path:name,fileCount:n,totalCount:n,depth:1,children:[]}]:[]
  }),
  GetAssetTree:()=>({nodes}),
  GetAssetVersions:id=>({itemId:id,latestVersion:1,pinnedVersion:0,versions:nodes.find(n=>n.itemId===id)?.versions??[]}),
  ReadAssetVersionContent:({itemId})=>({mediaUrl:detail(itemId).mediaUrl}),
  GetPreferences:()=>prefs, SavePreferences:p=>(prefs=p),
  ListPlugins:()=>plugins, GetMountPluginView:()=>'', GetRediscover:()=>[], GetSimilarItems:()=>[],
  GetCorruptState:()=>({isActive:false}), GetBridgeStatus:()=>({running:false,pairedCount:0}),
  GetCaptureStatus:()=>({enabled:false,active:false}), GetAISettings:()=>({settings:{},progress:{}}),
  GetEmbeddingStatus:()=>({}), GetAIProviderPresets:()=>[], GetDesktopIntegrationStatus:()=>({hotkeys:[]}),
  SetThumbPriority:()=>{}, SetPluginSlot:({visible,pluginId})=>{
    const label=document.querySelector('.plugin-slot-hint')
    if(visible&&label) label.textContent=plugins.find(p=>p.id===pluginId)?.name+' · 原型未连接桌面插件'
  },
}
window.mygo={async call(name,...args){
  const method=methods[name.replace(/^Assetry\./,'')]
  if(!method) throw Error('独立栏原型仅供浏览，未连接桌面服务')
  return method(...args)
}}

// 会话内初始展示资产库，使用原有的分隔线键盘操作适配较窄的画框。
import('../../../frontend/src/main.ts').then(async ()=>{
  document.querySelector('.primary-rail').setAttribute('aria-label','独立栏')
  if(embedded) {
    document.documentElement.classList.add('preparing')
    document.querySelector('.island-panes').getBoundingClientRect()
  }
  document.querySelector('[aria-label="资产库"]').click()
  if(innerWidth<=620) {
    document.querySelector('.sidebar-toggle').click()
  } else if(embedded && innerWidth<900) {
    await Promise.resolve()
    const edge=document.querySelector('.edge-handle-left')
    for(let step=0;step<7;step++) edge.dispatchEvent(new KeyboardEvent('keydown',{key:'ArrowLeft'}))
  }
  if(embedded) setTimeout(()=>document.documentElement.classList.remove('preparing'),750)
})
