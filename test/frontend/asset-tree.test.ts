import test from 'node:test'
import assert from 'node:assert/strict'
import { branchAssets, canDragTreeAsset, wheelCamera, branchCamera, createBranchTrail, glide, treeSeason, commitVersion, displayVersion, listAssets, moveNode, treeLayout, type TreeItem } from '../../frontend/src/utils/assetTree.ts'

import { treeSamples } from '../../frontend/src/mocks/treeSamples.ts'
import { blendFoliage, createBreeze, createTreeRoutes, displayTree, foliage, paintTree } from '../../frontend/src/utils/treePaint.ts'

function fixture(): TreeItem[] {
  return [
    { id: 'a', parent: '', name: '科研', kind: 'branch' },
    { id: 'b', parent: 'a', name: '组会', kind: 'branch' },
    { id: 'c', parent: '', name: '空枝', kind: 'branch' },
    { id: 'raw', parent: 'a', name: '草稿', kind: 'note', versions: [] },
    { id: 'off', parent: 'a', name: '已撤销', kind: 'note', retired: true, versions: [{ date: '2026-01-01', body: '保留', note: '' }] },
    ...Array.from({ length: 320 }, (_, i) => commitVersion({ id: String(i), parent: 'b', name: '流程'+i, kind: 'note' }, '初始流程', '', '2026-01-01')),
  ]
}

test('不展示空枝、普通内容或已撤销的资产，画廊与树计数同源', () => {
  const rows = fixture()
  const visible = treeLayout(rows, new Set(['a','b']))
  assert.equal(listAssets(rows, 'a').length, 320)
  assert.equal(visible.find(x => x.id === 'a')?.count, 320)
  assert.ok(visible.length < 12)
  assert.ok(visible.some(x => x.more && x.count === 320))
  assert.ok(!visible.some(x => ['c','off','raw'].includes(x.id)))
  assert.equal(treeLayout(rows,new Set()).length, 1)
  assert.deepEqual(treeLayout(rows.slice(0,5),new Set()), [])
  // 编排态下显示空分支以便拖入资产，但仍隐藏已撤销或无版本的普通内容
  const editingNodes = treeLayout(rows, new Set(['a','b']), [], new Map(), true)
  const emptyBranch = editingNodes.find(x => x.id === 'c')
  assert.ok(emptyBranch)
  assert.equal(emptyBranch.count, 0)
  assert.ok(!editingNodes.some(x => ['off','raw'].includes(x.id)))
})

test('移动只改归属和顺序，保留历史，防止循环或移入文件', () => {
  const rows = fixture()
  const moved = moveNode(rows,'1','a')
  assert.equal(listAssets(moved,'b').length,319)
  assert.equal(moved.find(x=>x.id==='1')?.versions,rows.find(x=>x.id==='1')?.versions)
  assert.equal(moveNode(rows,'a','b'),rows)
  assert.equal(moveNode(rows,'a','0'),rows)
  assert.equal(listAssets(moveNode(rows,'4','b','0'),'b')[0].id,'4')
})

test('新版本独立保存，固定 V2 时提交 V4 并重载不改变展示版本', () => {
  let item = fixture()[5]
  for (const v of [2,3]) item = commitVersion(item,'内容'+v,'优化'+v,'2026-01-0'+v)
  const pinned = { ...item, pin: 2 }
  const next = commitVersion(pinned,'内容4','改进','2026-01-04')
  assert.equal(pinned.versions?.length,3)
  assert.equal(displayVersion(JSON.parse(JSON.stringify(next)))?.body,'内容2')
  assert.equal(displayVersion({...next,pin:undefined})?.body,'内容4')
  assert.equal(displayVersion({...next,pin:8}),undefined)
  assert.throws(()=>commitVersion(next,'  ','','2026-01-05'))
  assert.equal(next.versions?.length,4)
})

test('开合分支保留同层原位，新内容不遮挡原有节点，快速收回恢复原坐标',()=>{
  const rows=fixture()
  rows.push({id:'another',kind:'branch',name:'手册',parent:''}, {...rows[5],id:'page',parent:'another'})
  const first=treeLayout(rows,new Set(['another']))
  const next=treeLayout(rows,new Set(['another','a','b']),first)
  for(const n of first) assert.equal(next.find(x=>x.id===n.id)?.y,n.y)
  for(const n of next) assert.ok(next.every(x=>x.id===n.id||x.depth!==n.depth||Math.abs(x.y-n.y)>=72))
  assert.deepEqual(treeLayout(rows,new Set(['another']),next),first)
})

test('画面有余位仍沿枝左移，连续展开、窄屏与缩放下优先保留新梢',()=>{
  const rows=fixture(), nodes=treeLayout(rows,new Set(['a','b']))
  let view={x:40,y:330,zoom:1}
  for(const parent of ['a','b']){
    const children=nodes.filter(n=>n.parent===parent)
    const next=branchCamera(view,children,1600,720)
    assert.ok(next.x<view.x-70)
    assert.ok(children.every(n=>n.x+next.x<1500 && n.y+next.y>=48 && n.y+next.y<=640))
    view={...view,...next}
  }
  const tips=nodes.filter(n=>n.parent==='b')
  const close=branchCamera({x:-740,y:0,zoom:1.65},tips,520,600)
  assert.ok(tips.every(n=>n.x*1.65+close.x<=432))
})

test('单次最多三个枝梢，多组目录逐页可达，资产总数不受预览限制',()=>{
  const rows=fixture()
  for(let i=0;i<7;i++) rows.push({id:'f'+i,parent:'b',kind:'branch',name:'流程'}, {...rows[5],id:'x'+i,parent:'f'+i})
  const seen=new Set<string>()
  for(let page=0;page<3;page++){
    const nodes=treeLayout(rows,new Set(['a','b']),[],new Map([['b',page]]))
    const children=nodes.filter(x=>x.parent==='b')
    assert.ok(children.length<=3)
    for(const n of children) seen.add(n.id)
    assert.ok(nodes.every(n=>n.depth===0 || n.x>=nodes.find(p=>p.id===n.parent)!.x+200))
  }
  assert.ok(seen.has('~b'))
  assert.equal([...seen].filter(id=>id.startsWith('f')).length,7)
  assert.equal(listAssets(rows,'b').length,327)
})

test('北半球本地日历逐日变化，跨年和闰日不跳季',()=>{
  const day=(m:number,d:number)=>treeSeason(new Date(2028,m-1,d,23,59))
  assert.deepEqual([3,6,9,12].map(m=>day(m,1).name),['春','夏','秋','冬'])
  assert.ok(day(2,29).progress>day(2,28).progress)
  assert.ok(day(1,1).progress>day(12,31).progress)
  assert.ok(day(4,8).progress>day(4,7).progress)
  assert.equal(day(2,29).name,'冬')
})

test('相邻目录按不同顺序展开仍保持层次，侧枝不会穿到下一组下方',()=>{
  const rows=treeSamples()
  const all=treeLayout(rows,new Set(['research','meeting','design','practice']))
  for(const order of [['practice','design','research','meeting'],['design','research','meeting','practice'],['research','meeting','design','practice']]){
    const open=new Set<string>()
    let nodes=treeLayout(rows,open)
    for(const id of order) {
      open.add(id)
      const next=treeLayout(rows,open,nodes)
      for(const n of nodes) assert.equal(next.find(x=>x.id===n.id)?.y,n.y)
      nodes=next
    }
    assert.deepEqual(nodes,all)
    const tips=nodes.filter(n=>n.kind!=='branch')
    for(const [i,n] of tips.entries()){
      if(i) assert.ok(n.y>=tips[i-1].y+80)
      const p=nodes.find(x=>x.id===n.parent)!
      assert.ok(Math.abs(n.y-p.y)<(n.x-p.x)*.8)
    }
  }
})

test('春芽变大、夏季结果、深秋疏叶和冬季积雪随日变化',()=>{
  assert.ok(foliage('春',.1).leaf<foliage('春',.9).leaf)
  assert.ok(foliage('夏',.8).fruit>foliage('夏',.1).fruit)
  assert.ok(foliage('秋',.9).leaf<foliage('秋',.2).leaf)
  assert.ok(foliage('冬',.5).snow>foliage('冬',.9).snow)
  assert.equal(foliage('春',.6).snow,0)
})

test('画面有空余时做短距离跟随，不强拉到中心，也不把边缘的父目录甩出窗口',()=>{
  const nodes=treeLayout(treeSamples(),new Set(['research','meeting']))
  const children=nodes.filter(n=>n.parent==='research')
  const parent=nodes.find(n=>n.id==='research')!
  const v={x:86,y:287,zoom:1}
  const next=branchCamera(v,children,1000,610,parent)
  assert.ok(v.x-next.x>=72&&v.x-next.x<=154)
  assert.ok(next.y>v.y&&next.y-v.y<90)
  const edge=branchCamera({...v,x:85-parent.x},children,1000,610,parent)
  assert.ok(edge.x+parent.x>=60&&edge.x+parent.x<85)
})

test('连续展开时以新梢可见为止，保留祖先参照物',()=>{
  const rows=treeSamples(), nodes=treeLayout(rows,new Set(['research','meeting','design']))
  const extent=Math.max(...nodes.filter(n=>!n.depth).map(n=>n.x))
  for(const span of [552,extent]) for(const width of [480,728,1000,1440]){
    const zoom=Math.min(1.12,(width-104)/span)
    let v={zoom,x:Math.max(0,(width-span*zoom-20)*.32),y:289}
    for(const id of ['research','meeting']){
      const parent=nodes.find(n=>n.id===id)!, children=nodes.filter(n=>n.parent===id)
      const next=branchCamera(v,children,width,610,parent)
      assert.ok(next.x<v.x && v.x-next.x<width*.32)
      assert.ok(Math.abs(v.y-next.y)<131)
      for(const n of children) assert.ok(n.x*zoom+next.x<=width-64 && n.y*zoom+next.y>=34 && n.y*zoom+next.y<540)
      v={...v,...next}
    }
  }
})

test('季节交界的叶量、果实和积雪连续，日历末端自然衔接',()=>{
  for(const [a,b] of [['春','夏'],['夏','秋'],['秋','冬'],['冬','春']] as const){
    const from=foliage(a,1), to=foliage(b,0)
    for(const key of ['leaf','snow','fruit','hue','moss'] as const) assert.ok(Math.abs(from[key]-to[key])<.001,key)
  }
})

test('高倍率窄窗沿点击位置退让，父目录和全部新梢仍可见',()=>{
  const nodes=treeLayout(treeSamples(),new Set(['design']))
  const parent=nodes.find(n=>n.id==='design')!, children=nodes.filter(n=>n.parent==='design')
  for(const w of [360,480,728]){
    const origin=w*.69, v={x:origin-2*parent.x,y:200,zoom:2}
    const dest={...v,...branchCamera(v,children,w,440,parent)}
    const x=dest.x+parent.x*dest.zoom
    assert.ok(x>=52 && x<origin && origin-x<=w*.38)
    for(const n of children) assert.ok(dest.x+n.x*dest.zoom<=w-84 && dest.y+n.y*dest.zoom<=360)
  }
})

test('全展开时每个互动枝梢避开图标和名称，换季后定位不变',()=>{
  const nodes=treeLayout(treeSamples(),new Set(['research','meeting','design','practice']))
  const scene=nodes.map(n=>({...n,growth:1}))
  const noop=()=>{}
  const ctx={canvas:{width:1200},getTransform:()=>({a:1,e:0}),beginPath:noop,lineTo:noop,
    closePath:noop,fill:noop,fillRect:noop,save:noop,translate:noop,rotate:noop,scale:noop,restore:noop} as unknown as CanvasRenderingContext2D
  const positions=(season:'夏'|'冬')=>{
    const tips:number[][]=[]
    paintTree(ctx,scene,false,()=>({climate:foliage(season,.55),emphasis:1,swing:0,shed:0}),
      (n,x,y,amount)=>{
        assert.equal(amount,1)
        for(const item of nodes) assert.ok(Math.abs(x-item.x)>55||y<item.y-18||y>item.y+72,n.name+' 枝梢碰到 '+item.name)
        tips.push([x,y])
      })
    assert.equal(tips.length,scene.length)
    return tips
  }
  assert.deepEqual(positions('夏'),positions('冬'))
})

test('反复半途反向沿用最初的镜头位置，手动接管后不再回跳',()=>{
  const trail=createBranchTrail()
  const start={x:113,y:289,zoom:1.12}
  const remaining=new Set(['research'])
  for(const offset of [0,51,94]){
    const middle={x:start.x-offset,y:start.y+offset/2,zoom:start.zoom-offset/400}
    assert.deepEqual(trail.open('research',middle),start)
    assert.deepEqual(trail.close('research',remaining),start)
  }
  trail.clear()
  const dragged={x:-152,y:260,zoom:.84}
  assert.deepEqual(trail.open('research',dragged),dragged)
  trail.open('meeting',{...dragged,x:-256})
  assert.deepEqual(trail.close('research',remaining),dragged)
  assert.equal(trail.close('meeting',remaining),undefined)
  trail.clear()
  assert.equal(trail.close('research',remaining),undefined)
})

test('镜头缓起缓停，全程单向且峰值速度不超过平均值的一倍半',()=>{
  const samples=Array.from({length:101},(_,i)=>glide(i/100))
  assert.equal(samples[0],0)
  assert.equal(samples.at(-1),1)
  const steps=samples.slice(1).map((n,i)=>n-samples[i])
  assert.ok(steps.every(d=>d>0 && d<=.015))
  assert.ok(steps[0]<.0001 && steps.at(-1)!<.0001)
})

test('换季途中再次改选从当前色板和叶量开始，最终落到指定季节',()=>{
  const summer=foliage('夏',.55), winter=foliage('冬',.55), spring=foliage('春',.55)
  const middle=blendFoliage(summer,winter,.4)
  assert.ok(middle.snow>0 && middle.snow<1 && middle.leaf>0 && middle.leaf<1)
  assert.deepEqual(blendFoliage(middle,spring,0),middle)
  for(const key of Object.keys(spring) as (keyof typeof spring)[]){
    assert.ok(Math.abs(blendFoliage(middle,spring,1)[key]-spring[key])<1e-8)
  }
})

test('普通滚轮双向缩放，像素、行、页输入均以指针为锚点且倍率受限',()=>{
  const view={x:-112,y:83,zoom:1.12}, x=573,y=218
  for(const [delta,unit] of [[96,0],[3,1],[1,2]]){
    const next=wheelCamera(view,x,y,-delta,unit)
    assert.ok(next.zoom>view.zoom && next.zoom<view.zoom*1.3)
    assert.ok(Math.abs((x-view.x)/view.zoom-(x-next.x)/next.zoom)<1e-6)
    assert.ok(Math.abs((y-view.y)/view.zoom-(y-next.y)/next.zoom)<1e-6)
    const back=wheelCamera(next,x,y,delta,unit)
    assert.ok(Math.abs(back.zoom-view.zoom)<1e-6 && Math.hypot(back.x-view.x,back.y-view.y)<1e-6)
  }
  assert.equal(wheelCamera({...view,zoom:1.99},x,y,-1100,0).zoom,2)
  assert.equal(wheelCamera({...view,zoom:.41},x,y,1000,0).zoom,.4)
})

test('树干和植被只用离散方点，生长结束后重绘保持相同粒子位置',()=>{
  const scene=treeLayout(treeSamples(),new Set(['research'])).map(n=>({...n,growth:1}))
  function samples(){
    const marks:number[][]=[]
    const ctx={canvas:{width:1200},getTransform:()=>({a:1,e:0}),fillRect:(...p:number[])=>marks.push(p)} as unknown as CanvasRenderingContext2D
    paintTree(ctx,scene,false,()=>({climate:foliage('夏',.55),emphasis:1,swing:0,shed:0}),()=>{})
    return marks
  }
  const dots=samples()
  assert.ok(dots.length>500)
  assert.ok(dots.every(([x,y,w,h])=>Number.isFinite(x+y)&&w===h&&w<=3.5))
  assert.deepEqual(samples(),dots)
})

test('首屏文件夹贴近对应枝段，三个位置各自留出图标空间',()=>{
  const roots=treeLayout(treeSamples(),new Set())
  const [above,end,below]=roots
  assert.ok(above.y>=-47 && above.y<=-29)
  assert.ok(below.y>=5 && below.y<=21)
  assert.ok(end.x-552<=55 && Math.abs(end.y+18+14)<12)
  assert.ok(above.x+90<below.x && below.x+100<end.x)
})

test('粒子更细密，主枝有连绵的苔面也有稀疏的空段',()=>{
  const scene=treeLayout(treeSamples(),new Set()).map(n=>({...n,growth:1}))
  const bands=Array<number>(27).fill(0)
  const ctx={canvas:{width:1200},getTransform:()=>({a:1,e:0}),fillStyle:'',
    fillRect(x:number,_y:number,w:number,h:number){
      assert.ok(w<=2.15&&w===h)
      const i=Math.floor(x/20)
      if(i>=0 && i<bands.length && parseInt(this.fillStyle.slice(3,5),16)>160) bands[i]++
    }}
  paintTree(ctx as unknown as CanvasRenderingContext2D,scene,false,
    ()=>({climate:foliage('夏',.55),emphasis:1,swing:0,shed:0}),()=>{})
  assert.ok(bands.some((_,i)=>i>=3&&bands.slice(i-3,i+1).every(n=>n>=38)),String(bands))
  assert.ok(bands.some((v,i)=>v<8 && bands[i+1]<8),String(bands))
})

test('鼠标掠过时只拨动近处的植被，快扫能越过采样间隔并随方向回弹',()=>{
  const run=(dx:number,elapsed:number)=>{
    const breeze=createBreeze()
    const buds=[{x:120,y:20}]
    breeze.move(120-dx,20,1,0,buds)
    assert.ok(breeze.move(120+dx,20,1,elapsed,buds))
    assert.equal(breeze.at(300,20,elapsed+75),0)
    const peak=breeze.at(120,20,elapsed+75)
    assert.ok(peak*dx>0)
    assert.ok(breeze.at(120,20,elapsed+235)*dx<0)
    assert.equal(breeze.active(elapsed+900),false)
    assert.equal(breeze.at(120,20,elapsed+900),0)
    return Math.abs(peak)
  }
  assert.ok(run(54,30)>run(-54,112))
})

test('缩到四成时首层文件夹避开枝条，放大后仍用原坐标',()=>{
  const scene=treeLayout(treeSamples(),new Set(['research'])).map(n=>({...n,growth:1}))
  const small=displayTree(scene,.4)
  const roots=small.filter(n=>!n.depth)
  assert.ok((26-roots[0].y)*.4>36 && (roots[1].x-552)*.4>31)
  assert.strictEqual(small[1],scene[1])
  assert.strictEqual(displayTree(scene,1),scene)
})

test('扫过只改变附近植被的绘制位置，木质颗粒和远端图案保持静止',()=>{
  const scene=treeLayout(treeSamples(),new Set()).map(n=>({...n,growth:1}))
  function render(force:number){
    const dots:number[][]=[]
    const ctx={canvas:{width:1200},getTransform:()=>({a:1,e:0}),fillStyle:'',
      fillRect(x:number,y:number){dots.push([x,y,parseInt(this.fillStyle.slice(1),16)])}}
    paintTree(ctx as unknown as CanvasRenderingContext2D,scene,false,
      ()=>({climate:foliage('夏',.55),emphasis:1,swing:0,shed:0}),()=>{},undefined,x=>x<100?force:0)
    return dots
  }
  const rest=render(0),blown=render(8)
  assert.equal(rest.length,blown.length)
  const moved=rest.filter(([x,y],i)=>x!==blown[i][0]||y!==blown[i][1])
  assert.ok(moved.length>100)
  assert.ok(moved.every(([x,,color])=>x<120 && (color>>8&255)>110))
})

test('开发经验绕开已有枝桠，整个动画中旧枝和植被的每个粒子原位保留',()=>{
  const rows=treeSamples()
  const open=treeLayout(rows,new Set(['practice','design','research','meeting']))
  function sample(progress:number,zoom:number,season:'夏'|'冬'){
    const scene=displayTree(open.map(n=>({...n,growth:n.parent==='practice'?progress:1})),zoom)
    const twigs:number[][]=[],leaves:number[][]=[]
    let id=''
    const ctx={canvas:{width:1200},getTransform:()=>({a:1,e:0}),fillRect(x:number,y:number){
      if(x<384 || x>610) return
      if(id==='design' && y>0) twigs.push([x,y])
      if(id==='scroll'||id==='archive') leaves.push([x,y])
    }}
    paintTree(ctx as unknown as CanvasRenderingContext2D,scene,false,key=>{
      id=key
      return {climate:foliage(season,.55),emphasis:1,swing:0,shed:0}
    },()=>{})
    let closest=Infinity
    for(const [x,y] of twigs) for(const [u,v] of leaves){
      if(Math.abs(x-u)<12) closest=Math.min(closest,Math.hypot(x-u,y-v))
    }
    assert.ok(closest>=9,'生长进度 '+progress+'，粒子间距 '+closest)
    return twigs
  }
  for(const zoom of [.4,1,2]) for(const season of ['夏','冬'] as const){
    const before=sample(0,zoom,season)
    assert.ok(before.length>40)
    for(const t of [.06,.12,.2,.3,.4,.55,.75,1,.7,.25,.08]){
      const tips=sample(t,zoom,season)
      assert.ok(tips.length>0)
      assert.deepEqual(tips,before)
    }
    assert.deepEqual(sample(0,zoom,season),before)
  }
})

test('只剩一两个目录或重新编排后，展开的上下分枝仍在主枝两侧',()=>{
  const rows=treeSamples().filter(n=>n.id!=='design')
  const solo=rows.filter(n=>n.id!=='practice')
  const open=new Set(['research','meeting','practice'])
  for(const items of [rows,solo,[...rows].reverse()]){
    const nodes=treeLayout(items,open)
    const roots=nodes.filter(n=>!n.depth)
    for(const n of nodes.filter(n=>n.depth===1)){
      assert.ok(n.parent===roots[0].id ? n.y<=-100 : n.y>=96,n.name+' '+n.y)
    }
  }
})

test('陡斜三叉保留中间主轴，两侧枝梢在末段分开，展开顺序不影响位置',()=>{
  const rows:TreeItem[]=[]
  for(const id of ['0','1','2']){
    rows.push({id,parent:'',kind:'branch',name:'目录'})
    for(let i=0;i<3;i++) rows.push({id:id+'-'+i,parent:id,kind:'note',name:'切片',
      versions:[{date:'2026-12-28',body:'示例',note:''}]})
  }
  const nodes=treeLayout(rows,new Set(['0','1','2']))
  assert.deepEqual(treeLayout(rows,new Set(['2','1','0']),treeLayout(rows,new Set(['2']))),nodes)
  for(const zoom of [.4,1,2]){
    const scene=displayTree(nodes.map(n=>({...n,growth:1})),zoom)
    const columns=new Map<string,Map<number,number[]>>()
    let id=''
    const ctx={canvas:{width:1400},getTransform:()=>({a:1,e:0}),fillRect(x:number,y:number){
      if(!id.includes('-')) return
      if(!columns.has(id)) columns.set(id,new Map())
      const band=Math.floor(x/6),data=columns.get(id)!
      if(!data.has(band)) data.set(band,[])
      data.get(band)!.push(y)
    }}
    paintTree(ctx as unknown as CanvasRenderingContext2D,scene,false,key=>{
      id=key
      return {climate:foliage('夏',.55),emphasis:1,swing:0,shed:0}
    },()=>{})
    for(const root of ['0','1','2']){
      const [top,mid,low]=scene.filter(n=>n.parent===root)
      assert.ok(mid.x>Math.max(top.x,low.x))
      for(const [a,b] of [[top,mid],[mid,low]]){
        const end=Math.min(a.x,b.x)
        let checked=0
        for(const [band,ys] of columns.get(a.id)!){
          if(band*6<end-68) continue
          const below=columns.get(b.id)!.get(band)
          if(!below) continue
          assert.ok(Math.max(...ys)+8<Math.min(...below),a.id+' 与 '+b.id+' 的枝梢相交')
          checked++
        }
        assert.ok(checked>=5)
      }
    }
  }
})

test('新枝按点击时的生长状态选路，旧枝和子梢保持原路径，彻底收回后才重新规划',()=>{
  const rows=treeSamples()
  const scene=(opened:string[],design=1,practice=1)=>treeLayout(rows,new Set(opened)).map(n=>({
    ...n,growth:n.parent==='design'?design:n.parent==='practice'?practice:1
  }))
  const samples=(paths:ReturnType<ReturnType<typeof createTreeRoutes>>,parent:string)=>
    paths.filter(p=>p.node.parent===parent).map(p=>Array.from({length:51},(_,i)=>p.line(i/50)))
  const both=['practice','design']
  const route=createTreeRoutes()
  const initial=samples(route(scene(['practice'])),'practice')
  const after=route(scene(both))
  assert.deepEqual(samples(after,'practice'),initial)
  const established=samples(after,'design')
  for(const t of [.78,.3,.08,.44,1]){
    const current=route(scene(both,1,t))
    assert.deepEqual(samples(current,'practice'),initial)
    assert.deepEqual(samples(current,'design'),established)
  }
  route(scene(['design']))
  const reopened=route(scene(both,1,.01))
  assert.deepEqual(samples(reopened,'design'),established)
  const detour=samples(reopened,'practice')
  const zoomed=scene(both)
  const small=route(zoomed,displayTree(zoomed,.4))
  const axis=small.find(p=>p.node.id==='color1')!
  const fork=small.find(p=>p.node.id==='color0')!
  assert.deepEqual(fork.line(0),axis.line(fork.at))
  assert.deepEqual(samples(route(zoomed),'practice'),detour)
  const partlyOpen=createTreeRoutes()
  partlyOpen(scene(['design'],.27))
  const midway=samples(partlyOpen(scene(both,.27,.01)),'practice')
  const delta=(a:typeof initial,b:typeof initial)=>Math.max(...a[0].map((p,i)=>Math.abs(p.y-b[0][i].y)))
  assert.ok(delta(initial,detour)>12)
  assert.ok(delta(initial,midway)>6 && delta(midway,detour)>6)
  assert.deepEqual(samples(partlyOpen(scene(both)),'practice'),midway)
  assert.deepEqual(samples(route(scene(['practice'])),'practice'),detour)
  assert.deepEqual(initial[0].at(-1),detour[0].at(-1))
  route(scene([]))
  assert.deepEqual(samples(route(scene(['practice'])),'practice'),initial)
})

test('分支画廊只取本枝及子枝，保留原顺序和离线项，按实际版号查找，失效固定不回退', () => {
  const versions = [2, 4].map(versionNum => ({versionNum, contentKind:'text', snapshotSha:String(versionNum), byteSize:1, note:'', mimeType:'', ext:'.txt', createdAt:''}))
  const nodes = [
    { id:'a', parentId:'', name:'分支', nodeKind:'branch' as const, sortOrder:0 },
    { id:'b', parentId:'a', name:'子枝', nodeKind:'branch' as const, sortOrder:1 },
    ...['a','b','','a'].map((parentId,i) => ({parentId, id:String(i), itemId:String(i), nodeKind:'asset' as const, name:'作品', sortOrder:i, versions, offline:true, pinnedVersion:[2,0,4,3][i], latestVersion:4})),
  ]
  assert.deepEqual(branchAssets(nodes,'a').map(x=>[x.itemId,x.version?.versionNum]), [['1',4],['0',2],['3',undefined]])
  assert.equal(branchAssets(nodes,'').length,4)
})

test('资产树仅非编排态的普通资产节点可直接拖出展示版副本', () => {
  assert.equal(canDragTreeAsset(false, { id: 'asset-1', kind: 'image' }), true)
  assert.equal(canDragTreeAsset(false, { id: 'asset-2', kind: 'note' }), true)
  assert.equal(canDragTreeAsset(true, { id: 'asset-1', kind: 'image' }), false)
  assert.equal(canDragTreeAsset(false, { id: 'branch-1', kind: 'branch' }), false)
  assert.equal(canDragTreeAsset(false, { id: '~branch-1', kind: 'gallery', more: true }), false)
  assert.equal(canDragTreeAsset(false, { id: '~root', kind: 'image' }), false)
})
