package facade

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	mediaCacheMaxFileBytes    = 256 << 10
	mediaCacheMaxTotalBytes   = 24 << 20
	mediaCacheMaxEntries      = 2048
	thumbFallbackMaxOrigBytes = 256 << 10
	mediaPathCacheMaxEntries  = 4096
)

type (
	mediaCacheEntry struct {
		key                                  string
		dev, ino                             uint64
		size, mtimeNs, version               int64
		modTime                              time.Time
		contentType, allowedRoot             string
		dangerous, isSVG                     bool
		data                                 []byte
		lastModHdr, contentLen, contentTyHdr []string
		prev, next                           *mediaCacheEntry
	}
	pathValidationKey   struct{ resolvedRoot, target string }
	pathValidationEntry struct {
		key        pathValidationKey
		dev, ino   uint64
		within     bool
		prev, next *pathValidationEntry
	}
	mediaFileCache struct {
		mu                          sync.Mutex
		maxEntries                  int
		maxTotalBytes, maxFileBytes int64
		entries                     map[string]*mediaCacheEntry
		head, tail                  *mediaCacheEntry
		totalBytes                  int64
		pathMu                      sync.RWMutex
		pathMaxEntries              int
		pathEntries                 map[pathValidationKey]*pathValidationEntry
		pathHead, pathTail          *pathValidationEntry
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
	return &mediaFileCache{maxEntries: maxEntries, maxTotalBytes: maxTotalBytes, maxFileBytes: maxFileBytes, entries: make(map[string]*mediaCacheEntry, min(maxEntries, 256)), pathMaxEntries: pathMaxEntries, pathEntries: make(map[pathValidationKey]*pathValidationEntry, min(pathMaxEntries, 256))}
}
func (e *mediaCacheEntry) prepareHeaders(path string) {
	if !e.modTime.IsZero() {
		e.lastModHdr = []string{e.modTime.UTC().Format(http.TimeFormat)}
	}
	e.contentLen = []string{strconv.Itoa(len(e.data))}
	if e.contentType != "" {
		e.contentTyHdr = []string{e.contentType}
	}
	e.isSVG = strings.EqualFold(filepath.Ext(path), ".svg")
}
func statDevIno(info os.FileInfo) (uint64, uint64, bool) {
	if info != nil {
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
			return uint64(st.Dev), st.Ino, true
		}
	}
	return 0, 0, false
}
func (c *mediaFileCache) linkFront(e *mediaCacheEntry) {
	e.prev, e.next = nil, c.head
	if c.head != nil {
		c.head.prev = e
	} else {
		c.tail = e
	}
	c.head = e
}
func (c *mediaFileCache) unlink(e *mediaCacheEntry) {
	if e.prev != nil {
		e.prev.next = e.next
	} else {
		c.head = e.next
	}
	if e.next != nil {
		e.next.prev = e.prev
	} else {
		c.tail = e.prev
	}
	e.prev, e.next = nil, nil
}
func (c *mediaFileCache) getByVersion(path string, version int64, allowedRoot string) (*mediaCacheEntry, bool) {
	if c == nil || path == "" || version <= 0 || allowedRoot == "" {
		return nil, false
	}
	c.mu.Lock()
	e, ok := c.entries[path]
	if !ok || e.version != version || e.allowedRoot != allowedRoot {
		c.mu.Unlock()
		return nil, false
	}
	if c.head != e {
		c.unlink(e)
		c.linkFront(e)
	}
	c.mu.Unlock()
	return e, true
}
func (c *mediaFileCache) getVerified(path string, info os.FileInfo) (*mediaCacheEntry, bool) {
	dev, ino, ok := statDevIno(info)
	if c == nil || !ok {
		return nil, false
	}
	size, mtimeNs := info.Size(), info.ModTime().UnixNano()
	c.mu.Lock()
	e, exists := c.entries[path]
	if !exists || e.dev != dev || e.ino != ino || e.size != size || e.mtimeNs != mtimeNs {
		c.mu.Unlock()
		return nil, false
	}
	if c.head != e {
		c.unlink(e)
		c.linkFront(e)
	}
	c.mu.Unlock()
	return e, true
}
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
	if old, ok := c.entries[path]; ok {
		c.totalBytes -= int64(len(old.data))
		c.unlink(old)
	}
	c.linkFront(e)
	c.entries[path] = e
	c.totalBytes += n
	for len(c.entries) > c.maxEntries || c.totalBytes > c.maxTotalBytes {
		back := c.tail
		if back == nil {
			break
		}
		c.unlink(back)
		delete(c.entries, back.key)
		c.totalBytes -= int64(len(back.data))
	}
	c.mu.Unlock()
}
func (c *mediaFileCache) stats() (entries int, totalBytes int64) {
	if c == nil {
		return 0, 0
	}
	c.mu.Lock()
	entries, totalBytes = len(c.entries), c.totalBytes
	c.mu.Unlock()
	return entries, totalBytes
}
func (c *mediaFileCache) withinRootCached(resolvedRoot, target string, info os.FileInfo) bool {
	if resolvedRoot == "" || target == "" {
		return false
	}
	dev, ino, hasID := statDevIno(info)
	if c == nil || !hasID {
		return targetWithinResolvedRoot(resolvedRoot, target)
	}
	key := pathValidationKey{resolvedRoot, target}
	c.pathMu.RLock()
	if pe, ok := c.pathEntries[key]; ok && pe.dev == dev && pe.ino == ino {
		within := pe.within
		c.pathMu.RUnlock()
		return within
	}
	c.pathMu.RUnlock()
	within := targetWithinResolvedRoot(resolvedRoot, target)
	c.pathMu.Lock()
	if pe, ok := c.pathEntries[key]; ok {
		pe.dev, pe.ino, pe.within = dev, ino, within
		c.pathMu.Unlock()
		return within
	}
	pe := &pathValidationEntry{key: key, dev: dev, ino: ino, within: within, next: c.pathHead}
	if c.pathHead != nil {
		c.pathHead.prev = pe
	} else {
		c.pathTail = pe
	}
	c.pathHead = pe
	c.pathEntries[key] = pe
	for len(c.pathEntries) > c.pathMaxEntries && c.pathTail != nil {
		back := c.pathTail
		c.pathTail = back.prev
		if c.pathTail != nil {
			c.pathTail.next = nil
		} else {
			c.pathHead = nil
		}
		delete(c.pathEntries, back.key)
	}
	c.pathMu.Unlock()
	return within
}
