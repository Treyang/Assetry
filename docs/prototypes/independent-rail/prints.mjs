// 离线样张。以版画、植物标本和几何练习拉开卡片的长宽比。
const repeat = (n, draw) => Array.from({length:n}, (_,i) => draw(i)).join('')
const circle = (x,y,r,c) => `<circle cx="${x}" cy="${y}" r="${r}" fill="${c}"/>`
const text = (label,x,y,size,color,font='Helvetica') => `<text x="${x}" y="${y}" font-family="${font}" font-size="${size}" fill="${color}">${label}</text>`
const ink='#1a2629', paper='#f2eedf', vermilion='#df542f'
const mountain = (h,scale,phase,color) => {
  const ridge = repeat(241,i => {
    const x=i*2
    const v=Math.sin(i/37+phase)+0.38*Math.cos(i/13+phase)+0.16*Math.sin(i/6)+0.07*Math.sin(i*1.3)+0.04*Math.cos(i*13)
    return ` ${x},${(h+scale*v).toFixed(1)}`
  })
  return `<polygon points="0,700${ridge} 480,700" fill="${color}"/>`
}
const leaf = (x,y,a,s,color) => `<g transform="translate(${x} ${y}) rotate(${a}) scale(${s})">
  <path fill="${color}" d="M0 0 Q-55 -96 18 -206 Q60 -80 0 0"/>
  <path fill="none" stroke="#ece8c7" opacity=".6" stroke-width="1.4" d="M0 10Q1 -90 18 -206"/>
</g>`
const sprig = (color) => `<path d="M52 660 Q124 277 376 44" stroke="${color}" stroke-width="4" fill="none"/>`+
  repeat(16,i=>{
    const t=i/16, x=52+144*t+180*t*t, y=660-766*t+150*t*t
    return leaf(x,y,i%2? 87-i*1.8 : -38+i*2.6, 1.13-0.038*i, color)
  })+leaf(334,85,44,.52,color)
const lines = (color) => repeat(49,i=>`<path d="M-15 ${100+i*6} C 125 ${430-i*3} 270 ${-155+i*12} 510 ${92+i*4}" stroke="${color}" stroke-width="2.8" fill="none"/>`)
const arcs = (color) => repeat(28,i=>`<rect x="${30+i*7}" y="${60+i*7}" width="${420-i*14}" height="520" rx="${210-i*7}" fill="none" stroke="${color}" stroke-width="3.8"/>`)
const prints = [
  ['远山 · 日出',620,paper, circle(328,165,80,vermilion)+mountain(304,74,2,'#adb6ae')+mountain(346,53,4,'#738b8c')+mountain(410,75,1,'#355353')+mountain(472,60,5,ink)+text('山　影',32,558,31,paper,'serif')+text('ALPINE STUDIES     /     01',34,589,12,paper)],
  ['潮汐研究 02',358,'#254eae','<g transform="translate(0 42)">'+lines('#ebe8d6')+'</g>'+text('Tide',295,78,80,paper,'Georgia')],
  ['橄榄枝标本',592,'#dedcc6',sprig('#3e503b')+text('Olea',282,512,69,ink,'Georgia')+text('EUROPAEA   /   03',290,540,15,ink)],
  ['回声 · 黑胶封套',480,'#ed713c',circle(240,240,209,ink)+repeat(26,i=>`<circle cx="240" cy="240" r="${80+i*4.7}" fill="none" stroke="#999d90" stroke-width="1.1"/>`)+circle(240,240,70,paper)+circle(240,240,9,ink)],
  ['包豪斯构成',608,'#f0e6d4',text('Form',22,125,125,ink)+text('B A U H A U S',30,162,18,ink)+repeat(12,i=>`<path d="M${30+i%4*105} ${180+Math.floor(i/4)*132}h105v132a105 132 0 0 1-105-132" fill="${[ink,vermilion,'#dfaf40','#346397'][i%4]}"/>`)],
  ['松林与湖',340,'#dce2e3',circle(122,122,62,'#f8eee0')+mountain(159,56,5,'#849caa')+mountain(216,44,2,'#385a6f')+mountain(269,53,1,'#1d3645')],
  ['拱门练习',510,'#e8d4bd',arcs('#ae432a')],
  ['青色植物图谱',580,'#203f61',sprig('#e7e2bf')],
  ['光的轨迹',380,ink,lines('#e1ac5a')],
  ['秋山',390,'#f4c770',circle(350,108,69,paper)+mountain(216,70,4,'#d17039')+mountain(270,74,1,'#863e30')+mountain(340,55,2,'#462c26')],
  ['蓝调构成',490,'#dfded0',repeat(4,i=>circle(145+i%2*190,150+Math.floor(i/2)*190,95,['#214b94','#558ab7',ink,'#224d81'][i]))],
  ['白夜',540,'#111d30',circle(220,188,103,'#f5d995')+mountain(340,66,1,'#506b96')+mountain(422,45,5,'#233e62')+mountain(525,59,2,'#16253c')],
]
export const images = prints.map(([name,height,bg,drawing])=>{
  const svg=`<svg xmlns="http://www.w3.org/2000/svg" width="480" height="${height}" viewBox="0 0 480 ${height}">
  <rect width="100%" height="100%" fill="${bg}"/>${drawing}
  <filter id="n"><feTurbulence type="fractalNoise" baseFrequency=".78" numOctaves="3" stitchTiles="stitch"/></filter>
  <rect width="100%" height="100%" opacity=".23" filter="url(#n)"/></svg>`
  return {name,height,url:'data:image/svg+xml;charset=utf-8,'+encodeURIComponent(svg)}
})
