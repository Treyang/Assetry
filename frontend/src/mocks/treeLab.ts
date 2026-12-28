import { createApp } from 'vue'
import TreeLab from './TreeLab.vue'
import '../styles/ds/colors.css'
import '../styles/ds/tokens.css'
import '../styles/ds/motion-tokens.css'

const scheme = matchMedia('(prefers-color-scheme: dark)')
function adapt() {
  document.documentElement.dataset.theme = scheme.matches ? 'dark' : 'light'
  if (location.protocol==='file:' && window.top === window) document.documentElement.style.setProperty('--lab-height', innerHeight + 'px')
}
adapt()
scheme.addEventListener('change', adapt)
window.addEventListener('resize', adapt)
createApp(TreeLab).mount('#app')
