// 只打包独立原型，避免把样本和调试入口写进桌面程序。
import { writeFile } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'
import { build } from 'vite'
import vue from '@vitejs/plugin-vue'

const out = process.argv[2]
if (!out?.endsWith('.html')) throw new Error('请指定一个新的 HTML 输出路径')
const [bundle] = await build({
  root: fileURLToPath(new URL('.', import.meta.url)), configFile: false, plugins:[vue()],
  define:{ 'process.env.NODE_ENV':'"production"' },
  build:{ write:false, target:'es2022', cssCodeSplit:false, minify:'esbuild',
    lib:{entry:'src/mocks/treeLab.ts', name:'AssetryTree', formats:['iife']} },
})
const js = bundle.output.find(x=>x.type==='chunk').code.replace(/<\/script/gi,'<\\/script')
const css = bundle.output.find(x=>x.fileName.endsWith('.css')).source.replace(/min-height:100dvh;?/g,'')
const page = '<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Assetry · 个人资产树原型</title><style>'+css+'</style><body><div id="app"></div><script>'+js+'</script></body></html>'
await writeFile(out,page,{flag:'wx'})
