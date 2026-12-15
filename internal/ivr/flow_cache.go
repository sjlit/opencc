package ivr

import "container/list"

const defaultFlowCacheSize = 1024

// flowCache is a small bounded LRU of compiled immutable flows. Evicting an
// entry never affects running actors: they keep the *Flow they started with.
type flowCache struct {
	max     int
	entries map[flowKey]*list.Element
	order   *list.List
}

type flowCacheItem struct {
	key  flowKey
	flow *Flow
}

func newFlowCache(max int) *flowCache {
	if max <= 0 {
		max = defaultFlowCacheSize
	}
	return &flowCache{
		max:     max,
		entries: make(map[flowKey]*list.Element, max),
		order:   list.New(),
	}
}

func (c *flowCache) get(key flowKey) *Flow {
	element, ok := c.entries[key]
	if !ok {
		return nil
	}
	c.order.MoveToFront(element)
	return element.Value.(*flowCacheItem).flow
}

func (c *flowCache) put(key flowKey, flow *Flow) {
	if element, ok := c.entries[key]; ok {
		element.Value.(*flowCacheItem).flow = flow
		c.order.MoveToFront(element)
		return
	}
	element := c.order.PushFront(&flowCacheItem{key: key, flow: flow})
	c.entries[key] = element
	for len(c.entries) > c.max {
		oldest := c.order.Back()
		if oldest == nil {
			break
		}
		c.order.Remove(oldest)
		delete(c.entries, oldest.Value.(*flowCacheItem).key)
	}
}

func (c *flowCache) len() int { return len(c.entries) }
