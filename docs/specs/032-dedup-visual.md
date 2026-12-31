# 032 · 资产库视觉相似图去重与建模弱提示（M2）

状态：已获秋老师拍板（2026-12-31），待 `031` 完成后在 `feat/030-032-sidebar-screenshots-dedup` 实施。

## 一、目标与范围

在 `031` 去重中心内新增 **「视觉相似」** 页签，复用仓库现成端侧能力（零新增第三方依赖、零云端上传）：

1. **视觉相似图检出（复用 `swift:vn-featureprint-v1`）**
   - 直接读取 `item_embeddings`（`space = 'image'`，`model_key = 'swift:vn-featureprint-v1'`）内存快照与无锁余弦点积计算（[embeddings.go](file:///Volumes/Tree/AI-related/projects/assetry/internal/core/embeddings.go)）。
   - 范围仍严格限定为**资产库图片**（排除收藏夹绑定项、截屏挂载、已软删除与缺失文件；已归属到 `031` 精确重复组的同内容副本不重复打扰）。
   - 针对尚未生成图片向量的资产库图片：明确展示「已建立索引 X / Y 张」，提供「补充视觉索引」触发既有后台嵌入队列（尊重 `pace` 负载节流，不阻塞主线程），绝不伪造结果。
   - 聚类采用高阈值（默认余弦相似度 `>= 0.92`，支持用户在界面内切换松紧挡位：`严格 0.95 / 标准 0.92 / 宽松 0.88`），并使用连通分量 + 单组上限防滚雪球误聚。
2. **推荐保留与并排清晰对照**
   - 推荐保留顺序（用户可手动切换）：资产树精选在用 > 像素分辨率更高（`pixel_w * pixel_h`）> 无损/原格式偏好（`.png`/`.tiff`/`.webp` 优于 `.jpg` 同分辨率）> 字节体积更大 > 最早入库。
   - 每组卡片并排显示：缩略图、分辨率（`W × H`）、文件格式、字节大小、相似度百分比、所属挂载/路径与资产树标记；支持点击放大检查细节差异。
3. **三选一明确分流（严守路线图：`相似度单独只能推荐`）**
   - **合并去重**：复用 `031` 的 `MergeDuplicateGroup`（同样继承血缘、出处、标签并集与备注增量合并，副本进系统废纸篓可撤回，硬保护只读与资产树在用项）。
   - **不是重复（永久忽略此对）**：写入已忽略对记录（按排序后的 `(minUID, maxUID)` 规范键持久化至应用偏好/库 `meta` JSON，**不升 SQLite V8**），下次重新扫描不再出现，严守路线图「*用户已经明确排除的关联不能因重算自动恢复*」。支持在界面底部「已忽略」入口查看并撤销忽略。
   - **保留两份（留作关联 / 改版参考）**：不删除任何文件，写入 `item_relations(from_uid=后者, to_uid=前者, kind='derived_from')` 并同样加入忽略列表避免反复提醒，衔接路线图 `T04` 作品与版本演进。
4. **3D 建模弱提示（独立折叠区，不纳入一键去重）**
   - 若资产库中存在多个已有缩略图/渲染预览（028 已支持）的 3D 模型文件（`.blend` / `.obj` / `.fbx` / `.glb` / `.gltf` / `.stl` 等），同样按 `item_embeddings(space='image')` 检出外观相近的模型组。
   - 单独放在折叠区 **「外观相近的模型（可能是不同版本）」**，只提供 **「保留两份并关联 / 忽略」**，默认**不纳入任何一键删除或一键去重操作**。

## 二、约束与不变量

- **不自动删视觉相似图**：视觉相似组绝不进入「一键去重」，必须逐组由人确认。
- **不改 SQLite V1–V7 迁移、不升 V8**：忽略对集合经 `meta` 表键值 `dedup_ignored_pairs_v1`（原子读写 JSON）持久化在当前库内，随每日备份一起保护，不污染外部挂载目录。
- **零新增依赖**：不引入额外 pHash/OpenCV/Python 依赖，完全复用现有 `ocr-helper` Swift `VNGenerateImageFeaturePrintRequest` 与 Go `embeddings.go`。

## 三、主要改动面

- `internal/core/dedup_visual.go`（新文件）：`ScanVisualDuplicates`、`IgnoreDuplicatePair`、`UnignoreDuplicatePair`、`ListIgnoredDuplicatePairs`、`LinkVisualPairAsRelated`。
- `internal/core/dedup_visual_test.go`（新文件）：测试高相似检出、精确重复剔除、阈值过滤、忽略对持久化不复活、关联不删原件、3D 模型独立分组与资产树/收藏/截屏隔离。
- `internal/facade/dedup.go` + `internal/facade/types.go`：暴露视觉去重扫描、忽略/撤销忽略、留作关联 RPC。
- `frontend/src/components/DedupModal.vue`：新增「精确重复 / 视觉相似」页签、相似度阈值选择、并排像素对比、三选一按钮、已忽略管理与 3D 建模折叠区。

## 四、验收判据（`verify`）

- Go 单测：
  - 基于真实可控 float32 向量矩阵（不依赖假数据绕过逻辑）验证余弦阈值 `0.95 / 0.92 / 0.88`、单组上限、收藏/截屏隔离、精确重复去重不重列；
  - 验证忽略对持久化（重开库后仍生效，撤销忽略后重新检出）；
  - 验证「保留两份并关联」只写 `item_relations` 且不删文件、并记为忽略；
  - 验证 3D 模型进入独立 `modelGroups`，不混入 `imageGroups`。
- 前端单测：`test/frontend/` 覆盖 `DedupModal.vue` 视觉页签切换、阈值变化、三选一动作接线、3D 模型折叠区文案。
- `./scripts/verify.sh` 全绿 + 重编产物并核查运行态。
