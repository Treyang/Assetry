import type { Slide } from './slides'
export interface Cell { value: string; formula?: string }
export interface Page { name: string; text: string; rows?: Cell[][]; image?: Blob; slide?: Slide }
const decoder = new TextDecoder()
export function csvRows(source: string): Cell[][] {
  const rows: Cell[][] = []
  let row: Cell[] = [], value = '', quoted = false, cells = 0
  for (let i=0; i<=source.length; i++) {
    const ch = source[i]
    if (ch === '"') {
      if (quoted && source[i+1] === '"') { value += ch; i++ }
      else quoted = !quoted
    } else if (ch === undefined || (!quoted && (ch === ',' || ch === '\n' || ch === '\r'))) {
      if (ch === undefined && !row.length && !value) break
      if (++cells > 50000) throw Error('表格超出五万格预览上限')
      row.push({value}); value = ''
      if (ch !== ',') {
        rows.push(row); row = []
        if (ch === '\r' && source[i+1] === '\n') i++
      }
    } else value += ch
  }
  return rows
}

function xml(data: Uint8Array) {
  if (!data || data.length > 8 << 20) throw Error('文档分卷缺失或过大')
  const str = decoder.decode(data)
  if (/<!ENTITY/i.test(str)) throw Error('不支持带有实体声明的文件')
  const doc = new DOMParser().parseFromString(str,'application/xml')
  if (doc.querySelector('parsererror')) throw Error('无法解析文档结构')
  return doc
}
const nodes = (el: Document | Element, name: string) => Array.from(el.getElementsByTagNameNS('*',name))
function paragraphs(doc: Document) {
  return nodes(doc,'p').map(p => p.textContent?.trim()).filter(Boolean).join('\n\n')
}
export function archiveRelative(base: string, href: string) {
  const parts = href.startsWith('/') ? [] : base.split('/').slice(0,-1)
  for (const part of href.split('/')) {
    if (part === '..') parts.pop()
    else if (part && part !== '.') parts.push(decodeURIComponent(part))
  }
  return parts.join('/')
}
export async function readPages(data: ArrayBuffer, ext: string): Promise<Page[]> {
  if (ext === 'csv') return [{name:'CSV',text:'',rows:csvRows(decoder.decode(data))}]
  const { unzipSync } = await import('fflate')
  const paths: string[] = []
  let total = 0
  const files = unzipSync(new Uint8Array(data), { filter: entry => {
    paths.push(entry.name)
    if (paths.length > 4096) throw Error('压缩包条目过多')
    if (ext === 'zip' || !/\.(xml|rels|opf|x?html?|svg|png|jpe?g|webp)$/i.test(entry.name)) return false
    total += entry.originalSize
    if (total > 48 << 20 || entry.originalSize > 12 << 20) throw Error('解压后超出预览上限')
    return true
  }})
  const image = (path: string) => files[path] && /\.(png|jpe?g|webp)$/i.test(path) ? new Blob([new Uint8Array(files[path])]) : undefined
  const relations = (file: string) => {
    const path = file.replace(/[^/]+$/, '_rels/$&.rels')
    return new Map(files[path] ? nodes(xml(files[path]),'Relationship').map(el => [el.getAttribute('Id'), archiveRelative(file,el.getAttribute('Target') || '')]) : [])
  }
  if (ext === 'zip') return [{name:'ZIP',text:paths.join('\n')}]
  if (ext === 'docx') return [{name:'DOCX',text:paragraphs(xml(files['word/document.xml']))}]
  if (ext === 'epub') {
    const pkg = nodes(xml(files['META-INF/container.xml']),'rootfile')[0]?.getAttribute('full-path') || ''
    const book = xml(files[pkg])
    const items = new Map(nodes(book,'item').map(el => [el.getAttribute('id'),archiveRelative(pkg,el.getAttribute('href') || '')]))
    return nodes(book,'itemref').map((ref,i) => {
      const file = items.get(ref.getAttribute('idref')) || '', doc = xml(files[file])
      const href = nodes(doc,'img')[0]?.getAttribute('src') || nodes(doc,'image')[0]?.getAttribute('xlink:href')
      const body = nodes(doc,'body')[0]
      body?.querySelectorAll('script,style').forEach(el => el.remove())
      return {name: nodes(doc,'title')[0]?.textContent || String(i+1),text:body?.textContent?.trim() || '',image:href ? image(archiveRelative(file,href)) : undefined}
    })
  }
  if (ext === 'pptx') {
    const { makeSlide } = await import('./slides.ts')
    const main = 'ppt/presentation.xml', presentation = xml(files[main])
    const order = relations(main)
    const size = nodes(presentation,'sldSz')[0]
    const shared = new Map<string,Document>()
    function layer(file:string, part:string) {
      const ref = Array.from(relations(file).values()).find(p => p.startsWith('ppt/'+part+'/'))
      if (!ref || !files[ref]) return
      if (!shared.has(ref)) shared.set(ref,xml(files[ref]))
      return {file:ref,doc:shared.get(ref)!}
    }
    return nodes(presentation,'sldId').map((entry,i) => {
      const file = order.get(entry.getAttribute('r:id') || '')
      if (!file) throw Error('幻灯片顺序引用缺失')
      const doc = xml(files[file]), rels = relations(file)
      const layout=layer(file,'slideLayouts'), master=layout && layer(layout.file,'slideMasters')
      const theme=master && layer(master.file,'theme')
      const layers=[master,layout].flatMap(l=>l?[l.doc]:[])
      const media=(id:string)=>{
        const path=rels.get(id)||''
        if (/\.svg$/i.test(path) && files[path]) return new Blob([new Uint8Array(files[path])],{type:'image/svg+xml'})
        return image(path)
      }
      return {name:'幻灯片 '+(i+1), text:paragraphs(doc), slide:makeSlide(doc,size,theme?.doc,media,layers)}
    })
  }
  const shared = files['xl/sharedStrings.xml'] ? nodes(xml(files['xl/sharedStrings.xml']),'si').map(n => n.textContent || '') : []
  const rels = relations('xl/workbook.xml')
  let count = 0
  return nodes(xml(files['xl/workbook.xml']),'sheet').map((sheet,i) => {
    const file = rels.get(sheet.getAttribute('r:id')) || 'xl/worksheets/sheet'+(i+1)+'.xml'
    const rows = nodes(xml(files[file]),'row').map(row => {
      const cells: Cell[] = []
      for (const el of nodes(row,'c')) {
        const addr = el.getAttribute('r')?.match(/^[A-Z]+/)?.[0] || ''
        const column = [...addr].reduce((v,ch) => v*26+ch.charCodeAt(0)-64,0) || cells.length+1
        if (column > 1024 || (count += Math.max(1,column-cells.length)) > 50000) throw Error('表格超出预览上限')
        while (cells.length+1 < column) cells.push({value:''})
        const raw = nodes(el,'v')[0]?.textContent ?? nodes(el,'is')[0]?.textContent ?? ''
        cells.push({value:el.getAttribute('t') === 's' ? shared[Number(raw)] ?? '' : raw, formula:nodes(el,'f')[0]?.textContent || undefined})
      }
      return cells
    })
    return {name:sheet.getAttribute('name') || String(i+1),text:'',rows}
  })
}
