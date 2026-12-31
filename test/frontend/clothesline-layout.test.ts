import { test } from 'node:test'
import assert from 'node:assert/strict'
import { computeClotheslineCapacity, layoutClotheslineSlots } from '../../frontend/src/utils/clotheslineLayout.ts'

const sample = (n: number) => Array.from({ length: n }, (_, i) => `thumb-${i}.png`)

test('未整理挂线：容量随侧栏宽度伸缩，素材充足取奇数对称，不足有多少放多少', () => {
  const many = sample(20)
  const narrow = computeClotheslineCapacity(156, many.length) // ~180px 侧栏
  const mid = computeClotheslineCapacity(236, many.length)    // ~260px 侧栏
  const wide = computeClotheslineCapacity(336, many.length)   // ~360px 侧栏

  assert.ok(narrow >= 3 && narrow % 2 === 1, `窄侧栏应取奇数并尽量填满: ${narrow}`)
  assert.ok(mid > narrow && mid % 2 === 1, `中侧栏应多于窄侧栏且保持奇数对称: ${mid}`)
  assert.ok(wide > mid && wide % 2 === 1, `宽侧栏应继续铺满且保持奇数对称: ${wide}`)
  assert.equal(wide, 11, '360px 侧栏（strip=336px）应能铺满 11 张缩略图')

  assert.equal(computeClotheslineCapacity(336, 4), 4, '素材不足 4 张时有多少放多少')
  assert.equal(computeClotheslineCapacity(336, 0), 0, '无素材时返回 0')
})

test('未整理挂线：拖拽缩放宽度时中心图严格锚定（offset=0），既有图偏移/倾角/动效参数零跳变', () => {
  const many = sample(20)
  const widths = [156, 180, 210, 236, 280, 310, 336, 220, 156]
  const baseline = layoutClotheslineSlots(many, 156)
  const center0 = baseline.find((s) => s.offset === 0)
  assert.ok(center0, '必须存在中心锚点槽位 offset=0')
  assert.equal(center0.src, 'thumb-0.png')

  const byKeyBaseline = new Map(baseline.map((s) => [s.src, s]))
  for (const w of widths) {
    const slots = layoutClotheslineSlots(many, w)
    const center = slots.find((s) => s.offset === 0)
    assert.ok(center, `宽度 ${w} 下必须保持中心锚点`)
    assert.equal(center.src, 'thumb-0.png', `宽度 ${w} 下中心图片绝不能改变`)
    // 验证视觉顺序严格按 offset 升序（从左到右）
    for (let i = 1; i < slots.length; i++) {
      assert.ok(slots[i].offset > slots[i - 1].offset, '槽位必须按 offset 从左到右有序排列')
    }
    // 所有在 156px 出现过的图片在任何宽度下都保持完全相同的偏移、倾角、阵风与周期
    for (const [src, baseSlot] of byKeyBaseline) {
      const cur = slots.find((s) => s.src === src)
      assert.ok(cur, `宽度 ${w} 下既有图片 ${src} 不应消失`)
      assert.equal(cur.offset, baseSlot.offset, `宽度 ${w} 下 ${src} 偏移不得跳变`)
      assert.equal(cur.tiltDeg, baseSlot.tiltDeg)
      assert.equal(cur.gustDeg, baseSlot.gustDeg)
      assert.equal(cur.swayDurSec, baseSlot.swayDurSec)
      assert.equal(cur.swayDelaySec, baseSlot.swayDelaySec)
      assert.equal(cur.zIndex, baseSlot.zIndex)
    }
  }
})
