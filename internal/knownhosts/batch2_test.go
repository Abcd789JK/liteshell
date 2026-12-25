package knownhosts

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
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

// 用户确认更新时只替换弹窗里看到的旧指纹，其他条目原样保留。
func TestReplaceOnlyExpectedFingerprint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known.json")
	if err := os.WriteFile(path, []byte(`{
  "h1:22": "SHA256:old",
  "h2:22": "SHA256:keep",
  "extra:22": 123
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(path)
	if err := s.Load(); err != nil {
		t.Fatal(err)
	}
	if err := s.Replace("h1:22", "SHA256:wrong", "SHA256:new"); !errors.Is(err, ErrMismatch) {
		t.Fatalf("旧指纹对不上应拒绝替换，得 %v", err)
	}
	if got := s.Check("h1:22", "SHA256:old"); got != Match {
		t.Fatalf("拒绝替换后旧指纹应保留，得 %v", got)
	}
	if err := s.Replace("h1:22", "SHA256:old", "SHA256:new"); err != nil {
		t.Fatal(err)
	}
	// 另一连接已先更新成同一指纹时，重复确认直接放行。
	if err := s.Replace("h1:22", "SHA256:old", "SHA256:new"); err != nil {
		t.Fatal(err)
	}
	if err := s.Replace("missing:22", "SHA256:old", "SHA256:new"); !errors.Is(err, ErrMismatch) {
		t.Fatalf("不存在的条目不应靠替换新建，得 %v", err)
	}
	reloaded := New(path)
	if err := reloaded.Load(); err != nil {
		t.Fatal(err)
	}
	if reloaded.Check("h1:22", "SHA256:new") != Match || reloaded.Check("h2:22", "SHA256:keep") != Match {
		t.Fatal("替换后新指纹和其他主机都应保留")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"extra:22": 123`) {
		t.Fatalf("读不懂的条目应原样保留：%s", data)
	}
}
