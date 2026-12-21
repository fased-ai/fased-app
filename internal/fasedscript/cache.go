package fasedscript

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
)

const defaultProgramCacheCap = 256

type programCacheKey struct {
	scriptID     string
	sourceSHA256 [32]byte
}

type programCacheEntry struct {
	key  programCacheKey
	prog *Program
}

// ProgramCache is a goroutine-safe bounded LRU cache of compiled immutable FasedScript ASTs
// keyed by (scriptID, sha256(source)). Failed compiles are never cached.
type ProgramCache struct {
	mu      sync.Mutex
	maxSize int
	ll      *list.List
	entries map[programCacheKey]*list.Element
}

// NewProgramCache creates a bounded LRU AST cache with the given capacity.
func NewProgramCache(maxSize int) *ProgramCache {
	if maxSize <= 0 {
		maxSize = defaultProgramCacheCap
	}
	return &ProgramCache{
		maxSize: maxSize,
		ll:      list.New(),
		entries: make(map[programCacheKey]*list.Element, maxSize),
	}
}

// Compile returns a cached immutable *Program for (scriptID, source) or compiles and caches it.
func (c *ProgramCache) Compile(scriptID, source string) (*Program, error) {
	key := programCacheKey{
		scriptID:     strings.TrimSpace(scriptID),
		sourceSHA256: sha256.Sum256([]byte(source)),
	}
	if c != nil {
		c.mu.Lock()
		if el, ok := c.entries[key]; ok {
			c.ll.MoveToFront(el)
			prog := el.Value.(*programCacheEntry).prog
			c.mu.Unlock()
			return prog, nil
		}
		c.mu.Unlock()
	}

	prog, err := Compile(source)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return prog, nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.entries[key]; ok {
		c.ll.MoveToFront(el)
		return el.Value.(*programCacheEntry).prog, nil
	}
	el := c.ll.PushFront(&programCacheEntry{key: key, prog: prog})
	c.entries[key] = el
	for c.ll.Len() > c.maxSize {
		back := c.ll.Back()
		if back == nil {
			break
		}
		c.ll.Remove(back)
		delete(c.entries, back.Value.(*programCacheEntry).key)
	}
	return prog, nil
}

// Len reports the number of cached AST programs.
func (c *ProgramCache) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}

var defaultProgramCache = NewProgramCache(defaultProgramCacheCap)

// CompileCached compiles FasedScript source using the package-level LRU AST cache
// keyed by (scriptID, sha256(source)).
func CompileCached(scriptID, source string) (*Program, error) {
	return defaultProgramCache.Compile(scriptID, source)
}

// SourceDigest binds a saved deployment to the exact program bytes.
func SourceDigest(source string) string {
	sum := sha256.Sum256([]byte(source))
	return hex.EncodeToString(sum[:])
}
