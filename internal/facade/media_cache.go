package facade

import (
	"container/list"
	"os"
	"sync"
	"syscall"
	"time"
)

const (
	// 单文件最大缓存体积（256 KiB）；512px JPEG 缩略图约 15-35 KiB。
	mediaCacheMaxFileBytes = 256 << 10
	// 媒体字节 LRU 缓存上限（24 MiB，可常驻约 700-1500 张 512px 缩略图）。
	mediaCacheMaxTotalBytes = 24 << 20
	// 媒体字节 LRU 缓存最大条目数。
	mediaCacheMaxEntries = 2048
	// 缩略图未就绪时允许回退原图的最大体积（256 KiB）；超过此阈值直接 404，避免 WebView 解码数 MB 原图。
	thumbFallbackMaxOrigBytes = 256 << 10
	// 规范路径与根目录边界校验 LRU 缓存上限。
	mediaPathCacheMaxEntries = 4096
)

type (
	mediaCacheEntry struct {
		key         string
		dev, ino    uint64
		size        int64
		mtimeNs     int64
		modTime     time.Time
		contentType string
		dangerous   bool
		data        []byte
		version     int64
		allowedRoot string
	}

	pathValidationKey struct {
		resolvedRoot string
		target       string
	}

	pathValidationEntry struct {
		key    pathValidationKey
		dev    uint64
		ino    uint64
		within bool
	}

	// mediaFileCache 维护两个有界 O(1) LRU 缓存：
	// 1. 媒体字节缓存：按路径索引，淘汰最久未访问条目，杜绝整表清空抖动；
	// 2. 路径边界校验缓存：缓存 EvalSymlinks + 根目录包含结果，消除热路径重复系统调用。
	mediaFileCache struct {
		mu            sync.Mutex
		maxEntries    int
		maxTotalBytes int64
		maxFileBytes  int64
		entries       map[string]*list.Element
		lru           *list.List
		totalBytes    int64

		pathMu         sync.Mutex
		pathMaxEntries int
		pathEntries    map[pathValidationKey]*list.Element
		pathLRU        *list.List
	}
)

func newMediaFileCache() *mediaFileCache {
	return newMediaFileCacheWithLimits(mediaCacheMaxEntries, mediaCacheMaxTotalBytes, mediaCacheMaxFileBytes, mediaPathCacheMaxEntries)
}

func newMediaFileCacheWithLimits(maxEntries int, maxTotalBytes, maxFileBytes int64, pathMaxEntries int) *mediaFileCache {
	if maxEntries <= 0 {
		maxEntries = mediaCacheMaxEntries
	}
	if maxTotalBytes <= 0 {
		maxTotalBytes = mediaCacheMaxTotalBytes
	}
	if maxFileBytes <= 0 {
		maxFileBytes = mediaCacheMaxFileBytes
	}
	if pathMaxEntries <= 0 {
		pathMaxEntries = mediaPathCacheMaxEntries
	}
	return &mediaFileCache{
		maxEntries:     maxEntries,
		maxTotalBytes:  maxTotalBytes,
		maxFileBytes:   maxFileBytes,
		entries:        make(map[string]*list.Element, min(maxEntries, 256)),
		lru:            list.New(),
		pathMaxEntries: pathMaxEntries,
		pathEntries:    make(map[pathValidationKey]*list.Element, min(pathMaxEntries, 256)),
		pathLRU:        list.New(),
	}
}

func statDevIno(info os.FileInfo) (uint64, uint64, bool) {
	if info == nil {
		return 0, 0, false
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
		return uint64(st.Dev), st.Ino, true
	}
	return 0, 0, false
}

// getByVersion 针对带 ?v= 版本号且路径与允许根目录均匹配的缓存条目走零系统调用快路径。
func (c *mediaFileCache) getByVersion(path string, version int64, allowedRoot string) (*mediaCacheEntry, bool) {
	if c == nil || path == "" || version <= 0 || allowedRoot == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[path]
	if !ok {
		return nil, false
	}
	e := elem.Value.(*mediaCacheEntry)
	if e.version != version || e.allowedRoot != allowedRoot {
		return nil, false
	}
	c.lru.MoveToFront(elem)
	return e, true
}

// getVerified 基于 Lstat 元信息校验缓存命中，并更新 LRU 热度。
func (c *mediaFileCache) getVerified(path string, info os.FileInfo) (*mediaCacheEntry, bool) {
	dev, ino, ok := statDevIno(info)
	if c == nil || !ok {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, exists := c.entries[path]
	if !exists {
		return nil, false
	}
	e := elem.Value.(*mediaCacheEntry)
	if e.dev != dev || e.ino != ino || e.size != info.Size() || e.mtimeNs != info.ModTime().UnixNano() {
		return nil, false
	}
	c.lru.MoveToFront(elem)
	return e, true
}

// put 写入或更新缓存条目，并按 LRU 顺序 O(1) 淘汰超限旧条目。
func (c *mediaFileCache) put(path string, e *mediaCacheEntry) {
	if c == nil || e == nil || path == "" {
		return
	}
	n := int64(len(e.data))
	if n > c.maxFileBytes || n > c.maxTotalBytes {
		return
	}
	e.key = path

	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.entries[path]; ok {
		old := elem.Value.(*mediaCacheEntry)
		c.totalBytes -= int64(len(old.data))
		elem.Value = e
		c.totalBytes += n
		c.lru.MoveToFront(elem)
	} else {
		elem := c.lru.PushFront(e)
		c.entries[path] = elem
		c.totalBytes += n
	}
	c.evictLocked()
}

func (c *mediaFileCache) evictLocked() {
	for c.lru.Len() > c.maxEntries || c.totalBytes > c.maxTotalBytes {
		back := c.lru.Back()
		if back == nil {
			break
		}
		old := back.Value.(*mediaCacheEntry)
		c.lru.Remove(back)
		delete(c.entries, old.key)
		c.totalBytes -= int64(len(old.data))
	}
}

// stats 返回当前字节缓存占用情况（供测试与基准验证使用）。
func (c *mediaFileCache) stats() (entries int, totalBytes int64) {
	if c == nil {
		return 0, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.totalBytes
}

// withinRootCached 带 dev/ino 绑定的有界 LRU 路径校验，避免热路径反复调用 EvalSymlinks。
// 注意：调用方必须先通过 os.Lstat 确认 target 为普通文件（非叶节点符号链接）。
func (c *mediaFileCache) withinRootCached(resolvedRoot, target string, info os.FileInfo) bool {
	if resolvedRoot == "" || target == "" {
		return false
	}
	dev, ino, hasID := statDevIno(info)
	if c == nil || !hasID {
		return targetWithinResolvedRoot(resolvedRoot, target)
	}
	key := pathValidationKey{resolvedRoot: resolvedRoot, target: target}

	c.pathMu.Lock()
	if elem, ok := c.pathEntries[key]; ok {
		pe := elem.Value.(*pathValidationEntry)
		if pe.dev == dev && pe.ino == ino {
			c.pathLRU.MoveToFront(elem)
			within := pe.within
			c.pathMu.Unlock()
			return within
		}
	}
	c.pathMu.Unlock()

	within := targetWithinResolvedRoot(resolvedRoot, target)

	c.pathMu.Lock()
	defer c.pathMu.Unlock()
	if elem, ok := c.pathEntries[key]; ok {
		pe := elem.Value.(*pathValidationEntry)
		pe.dev, pe.ino, pe.within = dev, ino, within
		c.pathLRU.MoveToFront(elem)
		return within
	}
	elem := c.pathLRU.PushFront(&pathValidationEntry{key: key, dev: dev, ino: ino, within: within})
	c.pathEntries[key] = elem
	for c.pathLRU.Len() > c.pathMaxEntries {
		back := c.pathLRU.Back()
		if back == nil {
			break
		}
		old := back.Value.(*pathValidationEntry)
		c.pathLRU.Remove(back)
		delete(c.pathEntries, old.key)
	}
	return within
}
