package knownhosts

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
)

// S1: 两连接同未知主机不同指纹，后确认不能覆写先保存。
func TestVerifyConcurrentDifferentFingerprint(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "known.json"))
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, fp := range []string{"SHA256:aaa", "SHA256:bbb"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = s.Verify("h:22", fp, func(string, string) bool { return true })
		}()
	}
	wg.Wait()
	ok, mismatch := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrMismatch):
			mismatch++
		default:
			t.Fatalf("意外错误 %v", err)
		}
	}
	if ok != 1 || mismatch != 1 {
		t.Fatalf("ok=%d mismatch=%d errs=%v", ok, mismatch, errs)
	}
}

// S1/S18: Record 不覆写不同指纹；两实例写不同主机不丢。
func TestRecordCASAndMergeAcrossInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known.json")
	a, b := New(path), New(path)
	if err := a.Load(); err != nil {
		t.Fatal(err)
	}
	if err := b.Load(); err != nil {
		t.Fatal(err)
	}
	if err := a.Record("h1:22", "SHA256:aaa"); err != nil {
		t.Fatal(err)
	}
	if err := b.Record("h1:22", "SHA256:bbb"); !errors.Is(err, ErrMismatch) {
		t.Fatalf("覆写不同指纹应 Mismatch，得 %v", err)
	}
	if err := b.Record("h2:22", "SHA256:ccc"); err != nil {
		t.Fatal(err)
	}
	c := New(path)
	if err := c.Load(); err != nil {
		t.Fatal(err)
	}
	if c.Check("h1:22", "SHA256:aaa") != Match || c.Check("h2:22", "SHA256:ccc") != Match {
		t.Fatal("两实例记录应合并保留")
	}
}
