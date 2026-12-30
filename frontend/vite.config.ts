import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

export default defineConfig({
  base: './',
  plugins: [vue(), {
    name: 'assetry-preview-boundary',
    generateBundle(_, bundle) {
      const formats = ['three', 'pdfjs-dist', 'fflate']
      const initial = new Set<string>()
      const walk = (name: string) => {
        const chunk = bundle[name]
        if (initial.has(name) || chunk?.type !== 'chunk') return
        initial.add(name)
        chunk.imports.forEach(walk)
      }
      const chunks = Object.values(bundle).filter(chunk => chunk.type === 'chunk')
      for (const chunk of chunks) if (chunk.isEntry) walk(chunk.fileName)
      for (const pkg of formats) {
        const parts = chunks.filter(c => c.moduleIds.some(id => id.includes('/node_modules/'+pkg+'/')))
        if (!parts.length || parts.some(c => initial.has(c.fileName))) this.error(pkg+' 必须按格式懒加载')
      }
      console.log('预览分包校验通过，主入口未静态加载 '+formats.join('、'))
    },
  }],
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    target: 'es2022',
    assetsInlineLimit: 4096,
  },
})
