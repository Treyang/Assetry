// 离线交互样本，文件与选择只在页面内存中保留。
const $ = s => document.querySelector(s)
const esc = s => String(s).replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;').replaceAll('"','&quot;')
const dialog = $('dialog')
const say = message => $('#notice').textContent = message
const btn = (id,label,cls='') => `<button data-do="${id}" class="${cls}">${label}</button>`
const svg = body => `<svg xmlns="http://www.w3.org/2000/svg" width="840" height="540" viewBox="0 0 840 540">${body}</svg>`
const uri = data => 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(data)
const tree = `<svg viewBox="0 0 60 64" aria-hidden="true"><path d="M28 60Q34 28 12 14M30 48Q30 31 52 17M25 29Q37 18 32 4M29 47L8 33M38 29L53 30" stroke="#856d55" stroke-width="2.4" stroke-dasharray="2 1" fill="none"/><path fill="#758864" d="M7 9h10v8H7zM28 3h8v8h-8zM3 29h10v7H3zM47 12h9v9h-9zM50 27h7v7h-7z"/></svg>`
function demoArt(template,n) {
  const bg=['#f4efdf','#fffdf8','#e4e8d7','#e7e2d8'][n%4]
  const color=['#786148','#232823','#234434','#3f4137'][n%4]
  const frame=`<rect width="840" height="540" fill="${bg}"/><g font-family="monospace" font-size="15" fill="${color}"><text x="32" y="42">ASSETRY / ${template?'FIGURES':'TYPE STUDY'}</text><text x="764" y="42">0${n+1}</text></g>`
  if(template){
    const k=[1,.73,.64,.58][n%4]
    return svg(frame+`<g fill="${color}"><text x="60" y="132" font-size="44" font-family="Georgia">Weekly Review</text><g transform="translate(60 176) scale(${k} 1)"><path d="M0 260H695M0 0V260" stroke="currentColor"/>${[80,140,95,198,168,225].map((h,i)=>`<rect x="${42+i*110}" y="${260-h}" width="60" height="${h}"/>`).join('')}</g>${n?'<text x="600" y="215" font-size="22">实验条件</text><path stroke="currentColor" d="M600 244H775M600 268H732M600 292H750"/>':''}</g>`)
  }
  return svg(frame+`<g stroke="${color}" stroke-opacity=".25" stroke-dasharray="5 6" fill="none"><path d="M0 177H840M0 410H840M300 70V470M530 70V470"/><circle cx="410" cy="293" r="118"/></g>
  <text x="415" y="407" text-anchor="middle" font-family="Georgia,serif" font-size="505" font-style="${n%2?'italic':'normal'}" fill="${n===0?'none':color}" stroke="${color}" stroke-width="2">a</text>
  <path d="M422 155Q435 ${80+n*5} ${531+n*7} 78Q510 155 422 155Z" fill="${n===0?'none':color}" stroke="${color}" stroke-width="2"/>
  <path d="M425 153Q460 116 505 92" fill="none" stroke="${bg}" stroke-width="3"/><text x="34" y="505" fill="${color}" font-size="16">字形演练 · 示意稿</text>`)
}
function sample(w,n){
  const data=demoArt(w.template,n)
  const label=(w.template?['宽标题','右侧留白']:['轮廓手稿','斜体试稿','正体试稿'])[n]||'另存稿 '+(n+1)
  return {name:label+'.svg',url:uri(data),file:new Blob([data],{type:'image/svg+xml'}),note:'',marks:[]}
}
function work(template=false,empty=false) {
  return {name:empty?'空白作品':template?'组会模板':'Assetry 字标',template,empty,branch:empty?'个人':template?'科研':'品牌',files:[],versions:[],view:null,adopt:null,pin:null,related:[],saved:false,
    missing:empty?'':template?'下次是否仍需呈现实验条件？':'实际采用的 a 原件尚未提供。y 的弯尾处理待核实，应用图标另算。',
    context:empty?'':template?'演示反馈 · 右侧还要放实验条件。':'会话摘录 · a 已完成，整套字标还在设计中。'}
}
const cases=[work(),work(true),work(false,true)]
let current=0,w=cases[0],review=false,zoom=false,fault='',loading=false
const displayed=()=>w.pin||w.versions.at(-1)
const ver=f=>w.versions.indexOf(f)+1
const name=f=>esc(f.name)
const version=f=>ver(f)?'V'+ver(f):'过程稿'
const pending=()=>displayed()&&w.view&&!ver(w.view)&&!w.related.includes(w.view)
const count=()=>cases.filter(c=>c.versions.length).length
const thumb=f=>`<img alt="" draggable="false" src="${f.url||uri(svg('<rect width="840" height="540" fill="#e7e5df"/><text x="330" y="325" font-size="112">文档</text>'))}">`
function figure(f,tag){
  const dots=f.marks.map(([x,y])=>`<i style="left:${x}%;top:${y}%"></i>`).join('')
  const body=f.url?thumb(f):`<pre>${esc(f.text||f.name)}</pre>`
  const focus=w.focus||[50,50]
  return `<figure><button class="art" style="--focus:${focus[0]}% ${focus[1]}%" data-do="mark:${w.files.indexOf(f)}" aria-label="标记${name(f)}的局部">${body}${dots}</button><figcaption>${tag} · ${name(f)}</figcaption></figure>`
}
function render(message){
  const desk=$('#desk'),f=w.view,d=displayed(),pair=pending()||ver(f)&&d!==f
  const pos=['aside','aside:last-child','.film','article'].map(s=>[$(s)?.scrollLeft||0,$(s)?.scrollTop||0])
  const focus=document.activeElement?.dataset.do
  $('#cases').innerHTML=cases.map((c,i)=>btn('case:'+i,c.name,i===current?'on':'')).join('')
  desk.className=review?'review':''
  const role=g=>w.related.includes(g)?'关联作品':ver(g)?version(g):g===w.adopt?'采用稿':'过程资料'
  desk.innerHTML=`
  <aside data-drop="files">
    <section data-drop="tree" class="tree">${tree}<div><b>${w.branch}分支</b><small>${d?'已上树 · 1 项':'拖采用稿到这里'}<br>全树 ${count()} 项</small></div></section>
    <section><div class="row"><h2>过程资料 · ${w.files.length}</h2><span class="grow"></span>${btn('add','＋ 选入')}</div>
    <div class="bank">${w.files.map((g,i)=>`<button draggable="true" data-do="pick:${i}" class="tile ${g===f?'on':''}">${thumb(g)}<span>${name(g)}<small>${role(g)}</small></span></button>`).join('')}</div>
    ${w.empty?'':btn('sample',w.files.length?'加一份演示新稿':'收下演示资料','wide')}
    <p>可多选文件，或直接拖入。点击查看，选定采用稿后再精选。</p></section>
    ${w.files.length?btn('save',w.saved?'过程已保留 · 再保存':'保存过程','wide'):''}
  </aside>
  <article data-drop="files">
    <div class="row"><h1>${w.name}</h1><span class="grow"></span>
    ${pair&&d.url&&f.url?btn('zoom',zoom?'完整对照':'局部对照'):''}
    ${d?btn('review',review?'退出回顾':'沉浸回顾'):''}</div>
    <div class="stage ${zoom&&pair?'zoom':''}">${!f?`<figure><h2>把这次工作收在一起</h2><p>一次拖入参考、手稿和成品，稍后再选采用稿。</p>${btn('add','选择文件','primary')}</figure>`:(pair?figure(d,'展示 '+version(d)):'')+figure(f,pending()?'待比较':ver(f)?'预览 '+version(f):role(f))}</div>
    ${f?`<div class="row"><small>${zoom?'以最近标记为中心，两稿同步放大':'点击稿面标记局部 · 可只留圈选'}</small><span class="grow"></span>${(w.lastMarked===d&&pair?d:f).marks.length?btn('undoMark','撤销标记'):''}</div>`:''}
    ${d?`<div class="row"><h2>版本切片 · ${w.versions.length}</h2><span class="grow"></span><small>展示 ${version(d)} · ${w.pin?'已固定':'跟随最新'}</small></div>
    <div class="film">${w.versions.map((g,i)=>btn('pick:'+w.files.indexOf(g),thumb(g)+'V'+(i+1)+(g===d?' · 展示':'')+(g===w.pin?' · 固定':''),g===f?'on':'')).join('')}</div>`:''}
  </article>
  <aside>
    <section><h2>${!d?'收下这次工作':pending()?'这份稿怎么用？':'继续与取用'}</h2>
    ${d?`<p>工作稿　${name(w.working)}<br>展示版　${version(d)} · ${name(d)}<br>预览中　${version(f)} · ${name(f)}</p>`:''}
    ${!f?'<p>没有采用稿也能先保留过程。</p>':!d?
      (f===w.adopt?btn('curate','快速精选','primary wide'):btn('adopt','选为采用稿','primary wide'))+
      (w.adopt?'<p>采用稿 · '+name(w.adopt)+'</p>':''):
      pending()?btn('new','保存为新版本','primary wide')+btn('link','作为关联作品','wide'):
      w.related.includes(f)?btn('unlink','撤销关联','wide'):
      (w.pin!==f?btn('pin','固定此版','wide'):'')+(w.pin?btn('unpin','跟随最新','wide'):'')}
    ${d&&w.template?'<p>改母版选新版，填入本周内容选关联。</p>':''}
    ${w.related.length?'<p>关联作品 · '+w.related.length+' 份，点左侧稿件可撤销</p>':''}</section>
    ${f?`<section><h2>留下判断</h2><p>${name(f)} · ${f.marks.length} 处标记</p><textarea aria-label="判断" placeholder="为什么这样改？可留空">${esc(f.note)}</textarea><p>随输入保留在本页，不增加版本。</p></section>`:''}
    ${w.context?`<section><h3>工作记录</h3><p>${w.context}</p><p>${w.missing}</p></section>`:''}
  </aside>`
  $('[data-do="resume"]').hidden=!w.files.length
  if(f) $('textarea').oninput=e=>{f.note=e.target.value}
  if(focus) document.querySelector('[data-do="'+focus+'"]')?.focus({preventScroll:true})
  ;['aside','aside:last-child','.film','article'].forEach((s,i)=>$(s)?.scrollTo(...pos[i]))
  $('.film button.on')?.scrollIntoView({block:'nearest',inline:'nearest'})
  if(message!==undefined)say(message)
}
function add(files) {
  w.files.push(...files)
  w.view=files.at(-1);w.working=w.view;w.focus=null
  w.saved=false
  review=zoom=false
  render('收下 '+files.length+' 份资料，原件保持不变。')
}
function denied(){
  if(!fault)return false
  say(fault==='deny'?'未获读取权限，未写入。':'模拟保存失败，原有资料保持不变。')
  fault=''
  return true
}
async function ingest(list){
  if(!list.length||loading||denied())return
  loading=true
  try{
    const files=[]
    for(const file of list){
      const f={file,name:file.name,note:'',marks:[]}
      if(file.size>16*1024*1024)throw Error('演示限单份 16 MiB')
      await file.slice(0,1).arrayBuffer()
      if(file.type.startsWith('image/')){
        f.url=URL.createObjectURL(file)
        const img=new Image();img.src=f.url;await img.decode()
      }else if(file.type.startsWith('text/'))f.text=(await file.slice(0,2400).text())
      files.push(f)
    }
    add(files)
  }catch(e){say('整批未收下，文件无法读取或预览。'+e.message)}
  finally{loading=false}
}
function modal(title,content,ok,submit){
  dialog.innerHTML=`<form><h2 id="caption">${title}</h2>${content}<div class="row"><button type="button" data-do="cancel">取消</button><button class="primary">${ok}</button></div></form>`
  dialog.querySelector('form').onsubmit=e=>{e.preventDefault();submit(new FormData(e.target));dialog.close()}
  dialog.showModal()
}
function commit(first){
  const f=w.view
  if(!f||ver(f)||w.related.includes(f)||first!==!displayed()||first&&w.adopt!==f)return
  if(denied())return
  w.working=f;w.versions.push(f);w.saved=true;zoom=false
  render(first?'已精选到'+w.branch+'分支 · 1 件作品':'已追加 '+version(f)+' · 仍是 1 件作品')
}
function resume(){
  const d=displayed()||w.adopt
  const picker=`<label>续作基础　<select name="base"><option value="">只带过程</option>${w.files.map((f,i)=>`<option value="${i}" ${f===d?'selected':''}>${version(f)} · ${name(f)}</option>`).join('')}</select></label>`
  const refs=w.files.map((f,i)=>`<label><input type="checkbox" name="file" value="${i}" ${!ver(f)&&f!==w.adopt&&!w.related.includes(f)?'checked':''}> ${name(f)} · ${version(f)}</label>`).join('')
  const notes=w.files.map((f,i)=>f.note||f.marks.length?`<label><input type="checkbox" name="note" value="${i}" ${f===d?'checked':''}> ${name(f)} · ${f.marks.length} 处标记 ${esc(f.note)}</label>`:'').join('')
  modal('继续 · '+w.name,picker+`<button type="button" data-do="take">单独下载基础文件</button><h3 style="margin-top:16px">一并带走的文件</h3>${refs}<h3>判断与问题</h3>${notes}
  ${w.context?`<label><input type="checkbox" name="context" checked> ${w.context}</label><p>${w.missing}</p>`:''}
  <p>导出 JSON，包含所选文件的完整数据和标记。请在分享前核对内容。</p>`,'导出接续资料',async data=>{
    const basis=w.files[data.get('base')]
    const files=new Set(data.getAll('file').map(i=>w.files[i]))
    if(basis)files.add(basis)
    const pack={作品:w.name,基础:basis?version(basis)+' · '+basis.name:'未指定，仅保留过程',记录:data.has('context')?w.context:'',待核对:w.missing,
      判断:data.getAll('note').map(i=>({序号:+i+1,来源:w.files[i].name,理由:w.files[i].note,标记百分比:w.files[i].marks})),文件:[]}
    const source=w
    try{
      for(const f of files){
        const url=await new Promise((resolve,reject)=>{const r=new FileReader();r.onload=()=>resolve(r.result);r.onerror=reject;r.readAsDataURL(f.file)})
        pack.文件.push({序号:source.files.indexOf(f)+1,名称:f.name,数据:url})
      }
      const a=document.createElement('a')
      a.href=URL.createObjectURL(new Blob([JSON.stringify(pack,null,2)],{type:'application/json'}))
      a.download=source.name+'-接续.json';a.click();setTimeout(()=>URL.revokeObjectURL(a.href),30000)
      say('已生成接续资料 · '+pack.基础+' · '+files.size+' 份文件')
    }catch{say('读取附件失败，未导出不完整的资料。')}
  })
  const base=dialog.querySelector('select'),take=dialog.querySelector('[data-do=take]')
  base.onchange=()=>{take.hidden=base.value===''}
  base.onchange()
  take.onclick=()=>{
    const f=w.files[base.value],a=document.createElement('a')
    a.href=URL.createObjectURL(f.file);a.download=f.name;a.click()
    setTimeout(()=>URL.revokeObjectURL(a.href),30000)
  }
}
document.addEventListener('click',e=>{
  const el=e.target.closest('[data-do]')
  if(!el||loading)return
  const [op,id]=el.dataset.do.split(':')
  const f=w.files[id]
  switch(op){
    case 'case':current=+id;w=cases[current];zoom=review=false;return render('已切换作品，之前的选择仍保留。')
    case 'add':return $('#input').click()
    case 'sample':if(!denied())add(w.files.length?[sample(w,w.files.length)]:Array.from({length:w.template?2:3},(_,n)=>sample(w,n)));return
    case 'pick':w.view=f;w.focus=f.marks.at(-1);zoom=false;return render('')
    case 'save':if(!denied()){w.saved=true;render('过程已保留在本页，可从「继续工作」导出。')}return
    case 'adopt':w.working=w.adopt=w.view;return render('可快速精选，或把采用稿拖到左上方的分支。')
    case 'curate':return commit(true)
    case 'new':return commit(false)
    case 'link':if(!denied()){w.related.push(w.view);if(w.working===w.view)w.working=w.versions.at(-1);zoom=false;render('已关联，未增加版本。')}return
    case 'unlink':w.working=w.view;w.related=w.related.filter(g=>g!==w.view);return render('已撤销关联，文件仍在。')
    case 'pin':w.pin=w.view;return render('展示已固定为 '+version(w.pin))
    case 'unpin':w.pin=null;return render('展示跟随最新，预览不变。')
    case 'mark':{
      if(zoom){zoom=false;return render('请在完整画面标记。')}
      const box=el.getBoundingClientRect()
      f.marks.push(e.detail?[(e.clientX-box.x)*100/box.width,(e.clientY-box.y)*100/box.height]:[50,50])
      w.focus=f.marks.at(-1);w.lastMarked=f;return render('已标记 '+f.name+'，未增加版本。')
    }
    case 'undoMark':{const g=w.lastMarked===displayed()&&w.view!==displayed()&&!w.related.includes(w.view)?w.lastMarked:w.view;g.marks.pop();w.focus=g.marks.at(-1);w.lastMarked=null;return render('标记已撤销。')}
    case 'zoom':zoom=!zoom;return render()
    case 'review':review=!review;return render()
    case 'cancel':return dialog.close()
    case 'resume':return resume()
    case 'setup':return modal('演练设置',`<label>下次收稿或保存　<select name="fault"><option value="">正常</option><option value="deny">模拟无权限</option><option value="fail">模拟保存失败</option></select></label><p>异常只触发一次。所有示意稿均为演示数据。刷新将清空本页。</p>`,'应用',data=>{fault=data.get('fault');say(fault?'已设置下一次异常。':'已恢复正常。')})
  }
})
$('#input').onchange=e=>{ingest([...e.target.files]);e.target.value=''}
document.addEventListener('dragstart',e=>{
  const tile=e.target.closest('.tile')
  if(tile)e.dataTransfer.setData('application/x-assetry-journey',tile.dataset.do.split(':')[1])
})
function clearDrops(){document.querySelectorAll('.over').forEach(el=>el.classList.remove('over'))}
document.addEventListener('dragover',e=>{e.preventDefault();clearDrops();e.target.closest('[data-drop]')?.classList.add('over')})
document.addEventListener('dragend',clearDrops)
document.addEventListener('dragleave',clearDrops)
document.addEventListener('drop',e=>{
  e.preventDefault();clearDrops()
  if(loading||dialog.open)return
  const area=e.target.closest('[data-drop]')?.dataset.drop
  if(area==='tree'){
    const f=w.files[e.dataTransfer.getData('application/x-assetry-journey')]
    if(!f||w.adopt!==f||displayed())return say('请先指定采用稿。已有作品请在中间对照新稿。')
    w.view=f;return commit(true)
  }
  if(area==='files')ingest([...e.dataTransfer.files])
})
document.addEventListener('keydown',e=>{
  if(dialog.open||e.target.matches('textarea,select,input'))return
  if(e.key==='Escape'&&review){review=zoom=false;render()}
  if(review&&['ArrowLeft','ArrowRight'].includes(e.key)){
    const f=w.versions[ver(w.view)-1+(e.key==='ArrowRight'?1:-1)]
    if(f){w.view=f;zoom=false;render()}
  }
})
add([sample(w,0),sample(w,1),sample(w,2)])
say('字形为演示稿 · 先保存过程，或直接点选一份采用稿。')
