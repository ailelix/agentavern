package websearch

import (
	"container/list"
	"sync"
	"time"
)

const (
	defaultCacheCap = 256
	defaultCacheTTL = 30 * time.Minute
)

type cacheEntry struct {
	key       string
	value     any
	expiresAt time.Time
}

type lruCache struct {
	mu    sync.Mutex
	cap   int
	ttl   time.Duration
	now   func() time.Time
	list  *list.List
	items map[string]*list.Element
}

func newLRUCache(capacity int, ttl time.Duration) *lruCache {
	if capacity <= 0 {
		capacity = defaultCacheCap
	}
	if ttl <= 0 {
		ttl = defaultCacheTTL
	}
	return &lruCache{
		cap:   capacity,
		ttl:   ttl,
		now:   time.Now,
		list:  list.New(),
		items: make(map[string]*list.Element, capacity),
	}
}

func (c *lruCache) get(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.items[key]
	if !ok {
		return nil, false
	}
	ent := elem.Value.(*cacheEntry)
	if !c.now().Before(ent.expiresAt) {
		c.list.Remove(elem)
		delete(c.items, key)
		return nil, false
	}
	c.list.MoveToFront(elem)
	return ent.value, true
}

func (c *lruCache) set(key string, value any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	exp := c.now().Add(c.ttl)
	if elem, ok := c.items[key]; ok {
		ent := elem.Value.(*cacheEntry)
		ent.value = value
		ent.expiresAt = exp
		c.list.MoveToFront(elem)
		return
	}
	ent := &cacheEntry{key: key, value: value, expiresAt: exp}
	elem := c.list.PushFront(ent)
	c.items[key] = elem
	for c.list.Len() > c.cap {
		back := c.list.Back()
		if back == nil {
			break
		}
		c.list.Remove(back)
		delete(c.items, back.Value.(*cacheEntry).key)
	}
}
