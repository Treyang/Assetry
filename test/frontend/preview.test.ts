import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { readFileSync } from 'node:fs'
import { groupSpace, slidePath } from '../../frontend/src/utils/slides.ts'
import { csvRows, archiveRelative, readPages } from '../../frontend/src/utils/documents.ts'
import { ensureModelNormals, nativePhoto, extension, mediaTime, previewFamily, readPreview, readBlend, fitSlide } from '../../frontend/src/utils/preview.ts'

test('真实 CSV 的换行、双引号、空值与公式文本原样保留', async () => {
  const csv = '"a,b","c""d",\r\n"line\n2",=SUM(A1),42\r\n'
  const expected = [['a,b','c"d',''],['line\n2','=SUM(A1)','42']].map(row=>row.map(value=>({value})))
  assert.deepEqual(csvRows(csv),expected)
  assert.deepEqual((await readPages(new TextEncoder().encode(csv).buffer,'csv'))[0].rows,expected)
  assert.throws(()=>csvRows(','.repeat(50001)),/上限/)
})
test('真实 ZIP 只列出目录，工作表支持根路径与相对关系',async()=>{
  const {zipSync} = createRequire(new URL('../../frontend/package.json',import.meta.url))('fflate')
  const zip = zipSync({'文档/文件.txt':new TextEncoder().encode('敏感正文'),'photo.png':new Uint8Array([1,2])})
  assert.equal((await readPages(zip.buffer,'zip'))[0].text,'文档/文件.txt\nphoto.png')
  assert.equal(archiveRelative('xl/workbook.xml','/xl/worksheets/sheet1.xml'),'xl/worksheets/sheet1.xml')
  assert.equal(archiveRelative('ppt/slides/slide1.xml','../media/image1.png'),'ppt/media/image1.png')
  await assert.rejects(readPages(new ArrayBuffer(3),'zip'))
})
test('格式、时长与本地预览限制',async()=>{
  for(const e of ['.GLB','obj','STL','.blend']) assert.equal(previewFamily(e),'model')
  for(const e of ['epub','.XLSX','csv','pptx','zip']) assert.equal(previewFamily(e),'document')
  assert.ok(nativePhoto('.dng') && nativePhoto('PSD') && !nativePhoto('jpg'))
  assert.equal(extension('.MOV'),'mov')
  assert.equal(previewFamily('rar'),'')
  assert.equal(mediaTime(Infinity),'')
  assert.equal(mediaTime(123.8),'2:03')
  await assert.rejects(readPreview('data:,a',65<<20,new AbortController().signal),/上限/)
  await assert.rejects(readPreview('data:,a',1,AbortSignal.abort()),/abort/i)
})
test('扩展隔离、标题和卡片动画的入口约束',()=>{
  const read = (name:string)=>readFileSync(new URL('../../frontend/src/'+name,import.meta.url),'utf8')
  const app=read('App.vue'), rail=read('components/PrimaryRail.vue')
  assert.match(app,/if \(pluginStageActive.value && !settingsOpen.value\) return[\s\S]*?void deleteItems/)
  assert.match(rail,/aria-pressed="pinned"/)
  assert.match(rail,/if \(pinned.value && !open\) return/)
  assert.match(rail,/data-tooltip-pos="bottom"/)
  assert.match(rail,/width: 44px/)
  assert.match(rail,/assetry\.png/)
  assert.match(rail,/toggle\(true, 120\)/)
  assert.match(rail,/toggle\(false, 220\)/)
  assert.doesNotMatch(read('components/SidebarNav.vue'),/pluginPages|open-plugin-page/)
  assert.match(read('composables/useCardMotion.ts'),/prefers-reduced-motion: reduce/)
  assert.match(read('components/GalleryView.vue'),/selectedIds.size > 1 && selectedIds.has/)
})

test('模型法线视图为缺失法线的网格补齐单位法线，保留已有的自定义法线', () => {
  const T = createRequire(new URL('../../frontend/package.json',import.meta.url))('three')
  const geometry = new T.BufferGeometry()
  geometry.setAttribute('position', new T.Float32BufferAttribute([0,0,0, 1,0,0, 0,1,0],3))
  const original = geometry.clone()
  const custom = new T.Float32BufferAttribute([0,1,0, 0,1,0, 0,1,0],3)
  original.setAttribute('normal',custom)
  const root = new T.Group().add(new T.Mesh(geometry), new T.Mesh(original), new T.Points())
  ensureModelNormals(root, T.Mesh)
  assert.deepEqual(Array.from(geometry.getAttribute('normal').array),[0,0,1, 0,0,1, 0,0,1])
  assert.equal(original.getAttribute('normal'),custom)
  assert.deepEqual(Array.from(custom.array),[0,1,0, 0,1,0, 0,1,0])
})

test('检查器和放大预览共用整页等比缩放，四边居中且不裁切',()=>{
  for (const [w,h] of [[254,143],[1008,606],[500,190],[320,540]]) {
    const {x,y,scale}=fitSlide(w,h,1280,720)
    assert.ok(x>=-1e-8 && y>=-1e-8 && Math.min(x,y)<1e-8)
    assert.ok(Math.abs(2*x+1280*scale-w)<1e-8)
    assert.ok(Math.abs(2*y+720*scale-h)<1e-8)
  }
})

test('组合图形先减去子坐标原点再缩放，非正方形仍保留两轴比例',()=>{
  const {sx,sy,dx,dy}=groupSpace(400,240,-25,16,200,80)
  assert.deepEqual([sx,sy,dx,dy],[2,3,50,-48])
  assert.deepEqual([(-25+10)*sx+dx,(16+20)*sy+dy],[20,60])
  assert.deepEqual(groupSpace(0,0,0,0,0,0),{sx:1,sy:1,dx:0,dy:0})
})

test('内置扩展使用主窗字号与间距，独立栏只有展开槽使用立体背景',()=>{
  for (const id of ['diary','quicknote']) {
    const css=readFileSync(new URL('../../internal/plugin/builtin/'+id+'/style.css',import.meta.url),'utf8')
    assert.doesNotMatch(css,/font-size:\s*[.\d]+(?:rem|px)|--dd-text-/)
    assert.match(css,/var\(--ds-ui-font-family\)/)
    assert.match(css,/var\(--ds-space-md\)/)
  }
  const rail=readFileSync(new URL('../../frontend/src/components/PrimaryRail.vue',import.meta.url),'utf8')
  const shell=rail.match(/\.primary-rail::before, \.rail-footer \{([^}]+)\}/)?.[1]
  assert.ok(shell && shell.includes('inset 0 0 0 var(--ds-border-width) var(--ds-border-subtle)') && !/gradient/.test(shell))
  assert.match(rail,/\.extension-tray\.expanded \{[^}]*inset/)
})

test('悬停到检查器复用一次模型转换，文件更新时重新读取',async t=>{
  const fetcher=t.mock.method(globalThis,'fetch',async()=>new Response('glTF'))
  const hover=new AbortController(), detail=new AbortController()
  const a=readBlend('assetry-media://item/a?v=1',hover.signal)
  hover.abort()
  const b=readBlend('assetry-media://item/a?v=1',detail.signal)
  assert.equal(await a,await b)
  assert.equal(fetcher.mock.callCount(),1)
  const next=await readBlend('assetry-media://item/a?v=2',detail.signal)
  assert.notEqual(next,await b)
  assert.equal(fetcher.mock.callCount(),2)
  detail.abort()
})

test('PPTX 开放折线按自身坐标缩放，保留直角且不闭合',()=>{
  const node=(localName:string, attrs:Record<string,string>, children:Element[]=[]) =>
    ({localName,children,getAttribute:(key:string)=>attrs[key]??null} as unknown as Element)
  const point=(op:string,x:string,y:string)=>node(op,{},[node('pt',{x,y})])
  const path=node('path',{w:'3905250',h:'228600'},[
    point('moveTo','0','0'),point('lnTo','0','228600'),point('lnTo','3905250','228600')
  ])
  assert.equal(slidePath(path,410,24),'M0,0 L0,24 L410,24')
})

test('模型卡面仅缓存当前文件版本，限制首帧总量，离屏后取消排队',async()=>{
  const {modelFrame,rememberFrame,queueModelCard}=await import('../../frontend/src/utils/modelCards.ts')
  rememberFrame('model?v=1','rendered')
  assert.equal(modelFrame('model?v=1'),'rendered')
  assert.equal(modelFrame('model?v=2'),undefined)
  for(let i=0;i<80;i++)rememberFrame(String(i),'image')
  assert.equal(modelFrame('model?v=1'),undefined)
  const calls:number[]=[]
  const a=new AbortController(), b=new AbortController()
  const jobs=[queueModelCard(true,a.signal,async()=>{calls.push(1)}),queueModelCard(true,b.signal,async()=>{calls.push(2)}),queueModelCard(false,a.signal,async()=>{calls.push(3)})]
  b.abort()
  await Promise.all(jobs)
  assert.deepEqual(calls,[1,3])
})

test('模型卡面不依赖悬停，详情双击与快速查看共用模型画布',()=>{
  const read=(name:string)=>readFileSync(new URL('../../frontend/src/'+name,import.meta.url),'utf8')
  const gallery=read('components/GalleryView.vue'), inspector=read('components/InspectorPanel.vue')
  assert.match(gallery,/<ContentFace v-if="item.item.group.cover.mediaUrl && previewFamily\(item.item.group.cover.ext\)==='model'"/)
  assert.match(read('components/ContentFace.vue'),/<ModelPreview v-if="previewFamily\(item.ext\)==='model'"/)
  assert.match(inspector,/@dblclick.capture="quickLookPreview"/)
  assert.match(inspector,/<Teleport to="#asset-quick-view" :disabled="!inQuickView">/)
  assert.match(read('App.vue'),/previewFamily\(item.ext\) === 'model'/)
})
