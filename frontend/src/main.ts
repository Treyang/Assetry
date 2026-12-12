import { createApp } from 'vue'
import './styles/ds/index.css'
import App from './App.vue'

// Pond 指针 / 键盘焦点分离：轻量监听切换 html[data-focus-source]（输入控件不受 pointer 抑制）。
if (typeof window !== 'undefined') {
  window.addEventListener('pointerdown', () => { document.documentElement.dataset.focusSource = 'pointer' }, { capture: true, passive: true })
  window.addEventListener('mousedown', () => { document.documentElement.dataset.focusSource = 'pointer' }, { capture: true, passive: true })
  window.addEventListener('keydown', (event) => {
    if (event.key === 'Tab' || event.key.startsWith('Arrow') || event.key === 'Enter' || event.key === ' ') {
      document.documentElement.dataset.focusSource = 'keyboard'
    }
  }, { capture: true })
}

createApp(App).mount('#app')
