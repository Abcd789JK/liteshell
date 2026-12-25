package files

import (
	"fmt"
	"testing"
)

func TestDirCacheBudgetAndMetadataBounded(t *testing.T) {
	c := newClient(nil)
	// 总条目预算：两个 60000 条目录只留最近一个。
	big := make([]Entry, 60000)
	c.mu.Lock()
	c.insertCacheLocked("/a", big)
	c.insertCacheLocked("/b", big)
	c.mu.Unlock()
	if c.cacheEntries > dirCacheEntriesMax || len(c.cache) != 1 {
		t.Fatalf("总条目应有界: entries=%d dirs=%d", c.cacheEntries, len(c.cache))
	}
	if _, ok := c.Cached("/b"); !ok {
		t.Fatal("最近目录应保留")
	}
	// 反复失效+重列：order/gen 不积累。
	for i := 0; i < 1000; i++ {
		dir := fmt.Sprintf("/d%d", i)
		c.Invalidate(dir)
		c.mu.Lock()
		c.insertCacheLocked(dir, []Entry{{Name: "x"}})
		c.mu.Unlock()
		c.Invalidate(dir)
	}
	if len(c.gen) != 0 || len(c.calls) != 0 {
		t.Fatalf("gen/calls 应清掉: gen=%d calls=%d", len(c.gen), len(c.calls))
	}
	if len(c.order) != len(c.cache) {
		t.Fatalf("order 与 cache 应一致: order=%d cache=%d", len(c.order), len(c.cache))
	}
}
