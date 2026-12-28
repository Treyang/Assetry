import type { TreeItem } from '../utils/assetTree.ts'

export function treeSamples(): TreeItem[] {
  const branch = (id:string, name:string, parent=''): TreeItem => ({ id, parent, name, kind:'branch' })
  const rows: TreeItem[] = [
    branch('research','科研'), branch('meeting','组会汇报','research'),
    { id:'check', parent:'meeting', kind:'note', name:'图表检查流程', usage:'组会前最后五分钟，逐页检查。', source:'三次组会反馈 · 演示文稿批注',
      versions:[
        { date:'2026-09-12', note:'先核对单位', body:'01   核对两轴的名称、单位和刻度。' },
        { date:'2026-10-08', note:'补上对照组', body:'01   核对两轴的名称、单位和刻度。\n02   标明对照组，统一同组的颜色。' },
        { date:'2026-12-20', note:'增加投影检查', body:'01   核对两轴的名称、单位和刻度。\n02   标明对照组，统一同组的颜色。\n03   全屏投影，退到最后一排读图例。' },
      ] },
    { id:'result', parent:'meeting', kind:'slides', name:'对照实验图版', source:'汇报模板.md',
      versions:[{ date:'2026-10-03', note:'左右并排', body:'左图    基线与误差范围\n右图    单一变量改变后的结果\n下栏    两组差异与结论适用范围' }] },
    { id:'conclusion', parent:'meeting', kind:'note', name:'如何讲负结果', source:'答辩复盘.md',
      versions:[{ date:'2026-11-14', note:'记录讲解顺序', body:'先说原本预期看到什么，再讲数据支持的范围。最后说清下一次实验能排除哪种解释。' }] },
    branch('design','配色手册'), branch('practice','开发经验'),
    { id:'scroll', parent:'practice', kind:'code', name:'瀑布流防跳位', source:'滚动性能记录.md',
      versions:[
        { date:'2026-11-06', note:'定位刷新干扰', body:'先看首张可见卡片的位置是否在后台刷新后改变。' },
        { date:'2026-11-07', note:'滚动时延后刷新', body:'滚动时合并后台刷新。用户发起的操作仍即时生效。' },
        { date:'2026-12-01', note:'恢复首张可见卡片', body:'记录首张可见卡片的 ID 和相对窗口的偏移。滚动停止后合并刷新，重新定位到原卡片与偏移。' },
      ] },
    { id:'archive', parent:'practice', kind:'note', name:'离线归档清单', offline:true, source:'移动硬盘 / 归档清单.md',
      versions:[{date:'2026-10-09',note:'快照保存在离线卷',body:''}] },
  ]
  const names=['松针','浅滩','珊瑚','暮色','青瓷','雨林','秋叶','灰岩']
  const hues=[92,191,9,258,164,135,38,215]
  for(let i=0;i<320;i++){
    const j=i%8, k=Math.floor(i/8)
    const colors=[20,35,58,78,92].map((l,n)=>'hsl('+((hues[j]+k+n*4)%360)+' '+(32+(k*7)%34)+'% '+l+'%)')
    rows.push({id:'color'+i,parent:'design',kind:'palette',name:names[j]+' '+String(k+1).padStart(2,'0'),
      source:'色阶练习 · 示例',versions:[{date:'2026-12-18',note:'五级明度',body:colors.join('\n')}]})
  }
  return rows
}
