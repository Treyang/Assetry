// 本机 Chrome 无头验收，使用隔离的临时配置与管道，直接打开离线文件。
import { spawn } from 'node:child_process'
import { mkdtemp } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setTimeout as wait } from 'node:timers/promises'
import assert from 'node:assert/strict'

const profile = await mkdtemp(join(tmpdir(),'assetry-rail-'))
const chrome=spawn('/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',[
  '--headless','--no-first-run','--disable-background-networking','--disable-extensions',
  '--remote-debugging-pipe','--user-data-dir='+profile,'about:blank'
],{stdio:['ignore','ignore','ignore','pipe','pipe']})
let serial=0, buffer='', sessionId
const pending=new Map(), errors=[]
chrome.stdio[4].setEncoding('utf8').on('data',data=>{
  const parts=(buffer+data).split('\0')
  buffer=parts.pop()
  for(const line of parts){
    const msg=JSON.parse(line)
    if(msg.method==='Runtime.exceptionThrown') errors.push(msg.params.exceptionDetails.exception?.description)
    if(msg.id){ pending.get(msg.id)?.(msg); pending.delete(msg.id) }
  }
})
async function send(method,params={}){
  const id=++serial
  const response=new Promise(done=>pending.set(id,done))
  chrome.stdio[3].write(JSON.stringify({id,method,params,sessionId})+'\0')
  const msg=await response
  if(msg.error) throw Error(msg.error.message)
  return msg.result
}
async function evaluate(expression){
  const r=await send('Runtime.evaluate',{expression,returnByValue:true})
  if(r.exceptionDetails) throw Error(r.exceptionDetails.exception.description)
  return r.result.value
}
const element=selector=>'document.querySelector('+JSON.stringify(selector)+')'
const exists=selector=>evaluate('!!'+element(selector))
const rect=selector=>evaluate(element(selector)+'.getBoundingClientRect().toJSON()')
const mouse=(type,x,y,buttons=0)=>send('Input.dispatchMouseEvent',{type,x,y,buttons,button:buttons||type==='mouseReleased'?'left':'none',clickCount:type==='mouseMoved'?0:1})
async function click(selector){
  const b=await rect(selector), x=b.x+b.width/2,y=b.y+b.height/2
  await mouse('mouseMoved',x,y)
  await mouse('mousePressed',x,y,1)
  await mouse('mouseReleased',x,y)
  await wait(390)
}
const timeout=setTimeout(()=>chrome.kill(),30000)
try {
  const {targetId}=await send('Target.createTarget',{url:'about:blank'})
  sessionId=(await send('Target.attachToTarget',{targetId,flatten:true})).sessionId
  await send('Runtime.enable')
  const size=width=>send('Emulation.setDeviceMetricsOverride',{width,height:820,deviceScaleFactor:1,mobile:false})
  await size(1280)
  await send('Page.navigate',{url:new URL('../../../dist/独立栏.html',import.meta.url).href})
  await wait(1100)
  const rail=await rect('.shell-rail'), shell=await rect('.app-shell')
  assert.equal(shell.left-rail.right,12)
  assert.equal(rail.top,shell.top)
  assert.equal(rail.bottom,shell.bottom)
  assert.equal(rail.width,52)
  assert.equal(await evaluate('document.querySelectorAll(".shell-rail button").length'),6)
  assert.ok(await exists('.asset-card img'))
  console.log('通过：独立栏 52px，间距 12px，六个入口，主窗上下对齐')
  const edge='.edge-handle-left', b=await rect(edge)
  await mouse('mousePressed',b.x+6,b.y+130,1)
  await mouse('mouseMoved',b.x+46,b.y+130,1)
  await mouse('mouseReleased',b.x+46,b.y+130)
  await wait(100)
  const divider=await rect(edge), arrow=await rect('.nav-arrow-btn:last-child')
  assert.equal((await rect('.pane-left')).width,300)
  assert.ok(Math.abs(divider.x+6-arrow.x-arrow.width/2-5.1875)<1)
  assert.equal((await rect('.shell-rail')).x,rail.x)
  console.log('通过：抽屉 260 → 300px，前进箭头与边界误差小于 1px，独立栏不动')
  await click('.asset-card')
  assert.ok(await exists('.pane-right'))
  const tab='[aria-label="收藏夹"]', target=await rect(tab)
  const x=target.x+target.width/2,y=target.y+target.height/2
  await mouse('mouseMoved',x,y)
  await wait(180)
  assert.equal(await evaluate('document.querySelector(".ds-icon-tooltip.is-right.is-open")?.textContent'),'收藏')
  await mouse('mousePressed',x,y,1)
  await wait(140)
  const pressed=(await rect(tab)).width/target.width
  await mouse('mouseReleased',x,y)
  await wait(400)
  assert.ok(Math.abs(pressed-.94)<.002)
  assert.equal((await rect(tab)).width,target.width)
  console.log('通过：右侧短提示，实测按压比例 '+pressed.toFixed(2)+'，松开复位')
  assert.ok(await exists('.post-card'))
  await click('[aria-label="扩展"]')
  assert.ok(await evaluate('document.querySelector(".sidebar").textContent.includes("快捷便签")'))
  await click('.rail-brand')
  assert.ok(await exists('.is-home canvas'))
  assert.ok(!await exists('.pane-left'))
  await click('[aria-label="资产库"]')
  assert.ok(await exists('.pane-left .mount-row'))
  await click('.sidebar-toggle')
  assert.ok(!await exists('.pane-left'))
  await click('[aria-label="资产库"]')
  assert.ok(await exists('.pane-left'))
  console.log('通过：卡片详情、收藏、扩展、主页、资产库及重复点按展开')
  await click('[aria-label="同步刷新"]')
  assert.ok(await exists('.asset-card'))
  await click('[aria-label="打开设置"]')
  assert.ok(await exists('.settings-embedded'))
  await click('.sidebar-toggle')
  assert.ok(await exists('.asset-card'))
  console.log('通过：刷新、设置与返回')
  const input=element('.search-shell input')
  await evaluate(input+'.value="不存在的样张";'+input+'.dispatchEvent(new Event("input"))')
  await wait(500)
  assert.ok(!await exists('.asset-card'))
  await evaluate(input+'.value="";'+input+'.dispatchEvent(new Event("input"))')
  await wait(500)
  assert.ok(await exists('.asset-card'))
  console.log('通过：空搜索结果与清除恢复')
  await size(728)
  await wait(600)
  assert.equal((await rect('.app-shell')).left-(await rect('.shell-rail')).right,8)
  assert.deepEqual(errors,[])
  console.log('通过：窄窗间距 8px，无运行异常')
} finally {
  clearTimeout(timeout)
  chrome.kill()
}
