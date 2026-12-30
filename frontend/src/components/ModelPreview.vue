<script lang="ts">
import * as T from 'three'
// 同一时刻只有同步绘制使用此画布，生成首帧后立即释放该模型的显存。
let cardRenderer: T.WebGLRenderer | undefined
</script>
<script setup lang="ts">
import { onMounted, onBeforeUnmount, ref } from 'vue'
import { modelFrame, rememberFrame, queueModelCard } from '../utils/modelCards'
import { OrbitControls } from 'three/examples/jsm/controls/OrbitControls.js'
import type { ItemSummaryDTO } from '../types/ipc'
import { extension, readBlend, readPreview, ensureModelNormals } from '../utils/preview'
const props = defineProps<{ item: ItemSummaryDTO; compact?: boolean }>()
const host = ref<HTMLElement>(), mode = ref(0), error = ref('')
const abort = new AbortController()
const blend = extension(props.item.ext) === 'blend'
const poster = ref(modelFrame(props.item.mediaUrl))
const loading = ref(!(props.compact && poster.value))
const scene = new T.Scene(), camera = new T.PerspectiveCamera(40,1,.01,100)
const white = new T.MeshStandardMaterial({ color:0xeeeeee, side:T.DoubleSide })
const normals = new T.MeshNormalMaterial({side:T.DoubleSide})
let renderer: T.WebGLRenderer | undefined, orbit: OrbitControls | undefined, observer: ResizeObserver | undefined
function draw() { renderer?.render(scene,camera) }
function material(i: number) {
  mode.value = i
  scene.overrideMaterial = [null,white,normals][i]
  draw()
}
async function parse(data: ArrayBuffer) {
  const ext = extension(props.item.ext)
  if (ext === 'obj') {
    const { OBJLoader } = await import('three/examples/jsm/loaders/OBJLoader.js')
    return new OBJLoader().parse(new TextDecoder().decode(data))
  }
  if (ext === 'stl') {
    const { STLLoader } = await import('three/examples/jsm/loaders/STLLoader.js')
    const geometry = new STLLoader().parse(data)
    return new T.Mesh(geometry, white)
  }
  const { GLTFLoader } = await import('three/examples/jsm/loaders/GLTFLoader.js')
  const manager = new T.LoadingManager()
  manager.setURLModifier(url => {
    if (/^(blob:|data:)/.test(url)) return url
    throw Error('模型包含外部资源，仅支持内嵌纹理')
  })
  return (await new GLTFLoader(manager).parseAsync(data,'')).scene
}
function dispose(root: T.Object3D) {
  root.traverse(obj => {
    if (!(obj instanceof T.Mesh || obj instanceof T.Line || obj instanceof T.Points)) return
    obj.geometry.dispose()
    for (const mat of [obj.material].flat()) {
      for (const part of Object.values(mat)) if (part instanceof T.Texture) { part.image?.close?.(); part.dispose() }
      mat.dispose()
    }
  })
}
async function load() {
  try {
    if (props.compact && (poster.value = modelFrame(props.item.mediaUrl))) return
    const data = blend
      ? await readBlend(props.item.mediaUrl,abort.signal)
      : await readPreview(props.item.mediaUrl,props.item.sizeBytes,abort.signal,32<<20)
    if (abort.signal.aborted) return
    const model = await parse(data)
    if (!host.value || abort.signal.aborted) return dispose(model)
    ensureModelNormals(model, T.Mesh)
    const box = new T.Box3().setFromObject(model)
    const radius = box.getSize(new T.Vector3()).length()/2
    if (!Number.isFinite(radius) || !radius) { dispose(model); throw Error('没有可显示的几何体') }
    const root = new T.Group()
    model.position.sub(box.getCenter(new T.Vector3()))
    root.add(model)
    root.scale.setScalar(1/radius)
    const key = new T.DirectionalLight(0xffffff,1.65)
    key.position.set(-3,5,4)
    scene.add(root,new T.HemisphereLight(0xffffff,0x868695,1.25),key)
    camera.position.set(2,1.3,2.6)
    camera.lookAt(0,0,0)
    if (props.compact) {
      if (!cardRenderer || cardRenderer.getContext().isContextLost()) {
        cardRenderer = new T.WebGLRenderer({alpha:true,antialias:true})
        cardRenderer.setSize(512,512,false)
      }
      cardRenderer.render(scene,camera)
      poster.value = cardRenderer.domElement.toDataURL('image/png')
      rememberFrame(props.item.mediaUrl,poster.value)
      return
    }
    renderer = new T.WebGLRenderer({ alpha:true, antialias:true })
    renderer.setPixelRatio(Math.min(2,devicePixelRatio))
    host.value.append(renderer.domElement)
    orbit = new OrbitControls(camera, renderer.domElement)
    orbit.minDistance = .2
    orbit.maxDistance = 20
    orbit.addEventListener('change',draw)
    observer = new ResizeObserver(([entry]) => {
      const {width,height} = entry.contentRect
      if (!width || !height) return
      camera.aspect = width/height
      camera.zoom = Math.min(1,camera.aspect)
      camera.updateProjectionMatrix()
      renderer?.setSize(width,height,false)
      draw()
    })
    observer.observe(host.value)
    poster.value = undefined
  } catch (e) {
    if (!abort.signal.aborted) error.value = '模型预览失败 · '+String(e)
  } finally {
    loading.value = false
    if (props.compact) {
      abort.abort()
      dispose(scene)
      scene.clear()
      cardRenderer?.renderLists.dispose()
    }
  }
}
onMounted(() => {
  if (!props.compact) return load()
  if (poster.value) return
  return queueModelCard(blend,abort.signal,load)
})
onBeforeUnmount(() => {
  abort.abort()
  observer?.disconnect()
  orbit?.dispose()
  dispose(scene)
  white.dispose()
  normals.dispose()
  renderer?.dispose()
  renderer?.forceContextLoss()
})
</script>
<template>
  <div class="model" :class="{compact}" :aria-busy="loading">
    <div ref="host" class="viewport">
      <img v-if="poster && !error" :src="poster" alt="" draggable="false" />
      <span v-else-if="loading && compact" class="loading-mark" aria-label="正在绘制模型" />
      <span v-else-if="error || loading">{{ error || (blend ? '正在读取 Blender 场景…' : '正在读取模型…') }}</span></div>
    <div v-if="!compact && !loading && !error" class="modes">
      <button v-for="(label,i) in ['材质','白模','法线']" :key="i" :aria-pressed="mode===i" @click="material(i)">{{ label }}</button>
    </div>
  </div>
</template>
<style scoped>
.model { display: flex; flex-direction: column; background: var(--ds-background-secondary); border-radius: 12px; overflow: hidden; }
.viewport { position: relative; flex: 1; min-height: 0; overflow: hidden; }
.viewport :deep(canvas) { position: absolute; inset: 0; width: 100%; height: 100%; }
.viewport img { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: contain; }
.viewport span { position: absolute; inset: 0; display: grid; place-items: center; font-size: var(--ds-text-small); color: var(--ds-foreground-secondary); padding: 8px; }
.viewport .loading-mark { margin: auto; width: 18px; height: 18px; border: 2px solid var(--ds-border-subtle); border-top-color: var(--ds-foreground-secondary); border-radius: 50%; }
@media (prefers-reduced-motion: no-preference) { .loading-mark { animation: model-load 1s linear infinite; } }
@keyframes model-load { to { transform: rotate(360deg); } }
.model:not(.compact) .viewport { min-height: 240px; }
.modes { display: flex; justify-content: center; gap: 8px; padding: 8px; }
button[aria-pressed="true"] { color: var(--ds-accent-foreground); font-weight: 600; }
</style>
