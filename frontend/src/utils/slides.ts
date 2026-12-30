// 统一以 96 dpi 的原稿坐标布局，在最外层一次等比缩放。禁止把文件中的 XML 当作网页插入。
type NodeRef = Element | undefined | null
const children = (el: NodeRef, name: string) => Array.from(el?.children || []).filter(n => n.localName === name)
const one = (el: NodeRef, name: string) => children(el,name)[0]
const first = (el: NodeRef, name: string) => el?.getElementsByTagNameNS('*',name)[0]
const str = (el: NodeRef, key: string) => el?.getAttribute(key) || ''
const num = (el: NodeRef, key: string, fallback = 0) => {
  const raw = str(el,key)
  return raw && Number.isFinite(+raw) ? +raw : fallback
}
const units = (el: NodeRef, key: string, fallback = 0) => num(el,key,fallback*9525)/9525
const px = (v: number) => v+'px'
const box = (parent: HTMLElement, style: Partial<CSSStyleDeclaration>) => {
  const e = document.createElement('div')
  Object.assign(e.style,{boxSizing:'border-box'},style)
  parent.append(e)
  return e
}
export function groupSpace(w:number,h:number,x:number,y:number,cw:number,ch:number) {
  const sx=cw?w/cw:1, sy=ch?h/ch:1
  return {sx,sy,dx:x ? -x*sx : 0,dy:y ? -y*sy : 0}
}
// 自定义路径的坐标系独立于图形外框，开放的折线不能用矩形描边代替。
export function slidePath(path:Element, w:number, h:number) {
  const sx=w/(num(path,'w') || w*9525 || 1), sy=h/(num(path,'h') || h*9525 || 1)
  const commands:Record<string,string>={moveTo:'M',lnTo:'L',quadBezTo:'Q',cubicBezTo:'C',close:'Z'}
  const parts:string[]=[]
  for(const node of Array.from(path.children)){
    const cmd=commands[node.localName]
    if(!cmd)return ''
    const points=children(node,'pt')
    if(points.some(pt=>!Number.isFinite(+str(pt,'x')) || !Number.isFinite(+str(pt,'y'))))return ''
    parts.push(cmd+points.map(pt=>num(pt,'x')*sx+','+num(pt,'y')*sy).join(' '))
  }
  return parts.join(' ')
}
export interface Slide {
  width:number
  height:number
  paint:(host:HTMLElement,urls:string[])=>void
}
export function makeSlide(doc:Document, size:Element, theme:Document|undefined, image:(id:string)=>Blob|undefined, layers:Document[]=[]):Slide {
  const width=units(size,'cx'), height=units(size,'cy')
  if (!(width>0 && height>0 && width<=10000 && height<=10000)) throw Error('幻灯片尺寸无效')
  const palette:Record<string,string>={dk1:'000000',lt1:'ffffff',dk2:'25344a',lt2:'eeeeee',accent1:'4472c4'}
  for(const el of Array.from(first(theme?.documentElement,'clrScheme')?.children || [])){
    const color=el.firstElementChild
    palette[el.localName]=str(color,'lastClr')||str(color,'val')
  }
  Object.assign(palette,{tx1:palette.dk1,tx2:palette.dk2,bg1:palette.lt1,bg2:palette.lt2})
  function color(el:NodeRef,fallback='transparent') {
    if(one(el,'noFill')) return 'transparent'
    const fill=one(el,'solidFill') || el
    const code=str(one(fill,'srgbClr'),'val') || palette[str(one(fill,'schemeClr'),'val')] || str(one(fill,'sysClr'),'lastClr')
    if(!/^[a-f\d]{6}$/i.test(code))return fallback
    const tone=fill?.firstElementChild
    const mod=num(one(tone,'lumMod'),'val',100000)/100000, off=num(one(tone,'lumOff'),'val')/100000
    const rgb=[0,2,4].map(i=>Math.round(parseInt(code.slice(i,i+2),16)*mod+off*255))
    return 'rgba('+rgb.join(',')+','+num(one(tone,'alpha'),'val',100000)/100000+')'
  }
  function text(parent:HTMLElement, body:NodeRef, cell?:Element) {
    if(!body) return
    const props=cell||one(body,'bodyPr')
    const inset=['t','r','b','l'].map((key,i)=>px(units(props,cell?'mar'+key.toUpperCase():key+'Ins',i%2?9.6:4.8)))
    const anchor=str(props,'anchor')
    const area=box(parent,{position:'absolute',inset:'0',padding:inset.join(' '),display:'flex',flexDirection:'column',justifyContent:anchor==='ctr'?'center':anchor==='b'?'flex-end':'flex-start'})
    for(const para of children(body,'p')){
      const pp=one(para,'pPr'), level=one(one(body,'lstStyle'),'lvl'+(num(pp,'lvl')+1)+'pPr')
      const align=str(pp,'algn')||str(level,'algn')
      const sp=one(pp,'lnSpc'), pts=num(one(sp,'spcPts'),'val')/75
      const paragraph=box(area,{flex:'none',fontSize:'0px',whiteSpace:str(props,'wrap')==='none'?'pre':'pre-wrap',overflowWrap:'anywhere',textAlign:align==='ctr'?'center':align==='r'?'right':align==='just'?'justify':'left',marginLeft:px(units(pp,'marL')),textIndent:px(units(pp,'indent')),marginTop:px(num(first(one(pp,'spcBef'),'spcPts'),'val')/75),marginBottom:px(num(first(one(pp,'spcAft'),'spcPts'),'val')/75)})
      const defaults=one(pp,'defRPr'), base=one(level,'defRPr')
      for(const run of Array.from(para.children)){
        if(run.localName==='br'){paragraph.append(document.createElement('br'));continue}
        if(!['r','fld'].includes(run.localName))continue
        const attrs=one(run,'rPr')
        const get=(key:string)=>str(attrs,key)||str(defaults,key)||str(base,key)
        const span=document.createElement('span')
        const size=(Number(get('sz'))||1800)/75
        const family=str(one(attrs,'latin'),'typeface')||str(one(defaults,'latin'),'typeface')
        const east=str(one(attrs,'ea'),'typeface')||str(one(defaults,'ea'),'typeface')
        const faces=[family,east].filter(s=>/^[\p{L}\d ._-]+$/u.test(s)).map(s=>'"'+s+'"')
        Object.assign(span.style,{fontSize:px(size),fontFamily:[...faces,'Arial','"PingFang SC"','sans-serif'].join(','),fontWeight:get('b')==='1'?'bold':'normal',fontStyle:get('i')==='1'?'italic':'normal',textDecoration:get('u')==='sng'?'underline':'none',letterSpacing:px((Number(get('spc'))||0)/75),lineHeight:pts?px(pts):String(1.15*num(one(sp,'spcPct'),'val',100000)/100000),color:color(attrs,color(defaults,color(base,'#000')))})
        span.textContent=one(run,'t')?.textContent||''
        if (!paragraph.firstChild) span.textContent=str(one(pp,'buChar'),'char')+span.textContent
        paragraph.append(span)
      }
      if(!paragraph.hasChildNodes())paragraph.style.height=px(num(one(para,'endParaRPr'),'sz',1800)/75)
    }
  }
  function table(host:HTMLElement,tbl:Element,w:number,h:number) {
    const rows=children(tbl,'tr')
    const stops=(sizes:number[],length:number)=>{
      const total=sizes.reduce((a,b)=>a+b,0)||1
      const result=[0]
      for(const size of sizes) result.push(result[result.length-1]+size*length/total)
      return result
    }
    const x=stops(children(one(tbl,'tblGrid'),'gridCol').map(n=>units(n,'w')),w)
    const y=stops(rows.map(n=>units(n,'h')),h)
    rows.forEach((row,i)=>children(row,'tc').forEach((tc,j)=>{
      if(num(tc,'hMerge')||num(tc,'vMerge')||j>=x.length-1)return
      const p=one(tc,'tcPr')
      const cell=box(host,{position:'absolute',left:px(x[j]),top:px(y[i]),width:px(x[Math.min(x.length-1,j+num(tc,'gridSpan',1))]-x[j]),height:px(y[Math.min(y.length-1,i+num(tc,'rowSpan',1))]-y[i]),background:color(p),overflow:'hidden'})
      for(const k of ['L','R','T','B']){
        const line=one(p,'ln'+k)
        const side=({L:'left',R:'right',T:'top',B:'bottom'} as Record<string,string>)[k]
        if(line)cell.style.setProperty('border-'+side,px(units(line,'w',1))+' solid '+color(line,'#bbb'))
      }
      text(cell,one(tc,'txBody'),p)
    }))
  }
  const placeholders=new Map<string,Element>()
  const placeholderId=(ph:Element)=>str(ph,'idx') || str(ph,'type') || 'body'
  for(const layer of layers){
    for(const shape of Array.from(first(layer.documentElement,'spTree')?.children || [])){
      const ph=first(shape,'ph'), transform=one(one(shape,'spPr'),'xfrm')
      if(ph && transform)placeholders.set(placeholderId(ph),transform)
    }
  }
  return {width,height,paint(host,urls){
    const draw=(parent:HTMLElement,tree:NodeRef,background:boolean,depth=0)=>{
      if(depth>30)return
      for(const shape of Array.from(tree?.children||[])){
        const kind=shape.localName
        const ph=first(shape,'ph')
        if(background && ph)continue
        const sp=one(shape,'spPr')||one(shape,'grpSpPr')
        const xf=one(sp,'xfrm')||one(shape,'xfrm')||(ph && placeholders.get(placeholderId(ph)))
        if(!xf)continue
        const o=one(xf,'off'),e=one(xf,'ext'),w=units(e,'cx'),h=units(e,'cy')
        const item=box(parent,{position:'absolute',left:px(units(o,'x')),top:px(units(o,'y')),width:px(w),height:px(h),transform:'rotate('+num(xf,'rot')/60000+'deg) scale('+[num(xf,'flipH')?-1:1,num(xf,'flipV')?-1:1].join(',')+')'})
        if(kind==='grpSp'){
          const from=one(xf,'chOff'),ext=one(xf,'chExt')
          const {sx,sy,dx,dy}=groupSpace(w,h,units(from,'x'),units(from,'y'),units(ext,'cx'),units(ext,'cy'))
          draw(box(item,{transformOrigin:'0 0',transform:'matrix('+[sx,0,0,sy,dx,dy].join(',')+')'}),shape,background,depth+1)
          continue
        }
        const tbl=first(shape,'tbl')
        if(tbl){table(item,tbl,w,h);continue}
        if(kind==='pic'){
          if(background)continue
          const blob=image(str(first(shape,'svgBlip'),'r:embed'))||image(str(first(shape,'blip'),'r:embed'))
          if(blob){
            const img=document.createElement('img')
            img.src=URL.createObjectURL(blob);urls.push(img.src)
            Object.assign(img.style,{width:'100%',height:'100%',display:'block'})
            item.append(img)
          }
          continue
        }
        const line=one(sp,'ln'),geom=str(one(sp,'prstGeom'),'prst')
        const stroke=color(line,kind==='cxnSp'?'#555':'transparent'),lw=units(line,'w',1)
        const paths=children(one(one(sp,'custGeom'),'pathLst'),'path')
        if(paths.length){
          const ns='http://www.w3.org/2000/svg'
          const svg=document.createElementNS(ns,'svg')
          Object.assign(svg.style,{display:'block',width:px(Math.max(1,w)),height:px(Math.max(1,h)),overflow:'visible'})
          for(const path of paths){
            const d=slidePath(path,w,h)
            if(!d)continue
            const curve=document.createElementNS(ns,'path')
            curve.setAttribute('d',d)
            curve.setAttribute('fill',str(path,'fill')==='none'?'none':color(sp))
            curve.setAttribute('stroke',str(path,'stroke')==='0'?'none':stroke)
            curve.setAttribute('stroke-width',String(lw))
            svg.append(curve)
          }
          item.append(svg)
          text(item,one(shape,'txBody'))
          continue
        }
        if(kind==='cxnSp'||geom==='line'){
          Object.assign(item.style,{background:stroke,height:px(lw),width:px(Math.hypot(w,h)),transformOrigin:'0 0',transform:'translateY('+px(num(xf,'flipV')?h:0)+') rotate('+Math.atan2(num(xf,'flipV')?-h:h,w)+'rad)'})
          continue
        }
        Object.assign(item.style,{background:color(sp,color(one(one(shape,'style'),'fillRef'))),outline:px(lw)+' solid '+stroke,outlineOffset:px(-lw/2),borderRadius:geom==='ellipse'?'50%':geom==='roundRect'?px(Math.min(w,h)/6):'0'})
        if(geom==='leftArrow')item.style.clipPath='polygon(0 50%,30% 0,30% 25%,100% 25%,100% 75%,30% 75%,30% 100%)'
        text(item,one(shape,'txBody'))
      }
    }
    host.style.background='#fff'
    for(const layer of [...layers,doc]){
      const root=layer.documentElement
      host.style.background=color(first(root,'bgPr'),host.style.background)
      draw(host,first(root,'spTree'),layer!==doc)
    }
  }}
}
