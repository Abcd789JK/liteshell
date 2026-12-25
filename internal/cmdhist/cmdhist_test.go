package cmdhist

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	s, err := Load(path) // 文件不存在不报错
	if err != nil {
		t.Fatalf("Load 不存在的文件: %v", err)
	}
	if got := s.List(); len(got) != 0 {
		t.Fatalf("空历史 List = %v", got)
	}
	for _, c := range []string{"ls -la", "cd /etc", "docker ps"} {
		if err := s.Add(c); err != nil {
			t.Fatalf("Add %q: %v", c, err)
		}
	}
	want := []string{"docker ps", "cd /etc", "ls -la"} // List 最新在前
	if got := s.List(); !reflect.DeepEqual(got, want) {
		t.Fatalf("List = %v, want %v", got, want)
	}
	// 文件里最旧在前、最新在后
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var disk struct {
		Commands []string `json:"commands"`
	}
	if err := json.Unmarshal(data, &disk); err != nil {
		t.Fatal(err)
	}
	if want := []string{"ls -la", "cd /etc", "docker ps"}; !reflect.DeepEqual(disk.Commands, want) {
		t.Fatalf("文件 commands = %v, want %v", disk.Commands, want)
	}
	if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("权限 = %v, err = %v, want 0600", info.Mode().Perm(), err)
	}
	s2, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s2.List(); !reflect.DeepEqual(got, want) {
		t.Fatalf("重读 List = %v, want %v", got, want)
	}
	// List 是副本，改它不影响 Store
	got := s2.List()
	got[0] = "改掉"
	if s2.List()[0] == "改掉" {
		t.Fatal("List 不是副本")
	}
}

func TestUnknownFieldsPreserved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	orig := `{"commands":["ls"],"futureField":{"x":1},"note":"keep"}`
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Add("pwd"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	var future map[string]int
	if err := json.Unmarshal(fields["futureField"], &future); err != nil || future["x"] != 1 {
		t.Fatalf("未知字段 futureField 丢了: %s", data)
	}
	if string(fields["note"]) != `"keep"` {
		t.Fatalf("未知字段 note 丢了: %s", data)
	}
	if got, want := s.List(), []string{"pwd", "ls"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("List = %v, want %v", got, want)
	}
}

func TestBrokenBackupAndNoOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "history.json")
	garbage := []byte("{不是 json")
	if err := os.WriteFile(path, garbage, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err == nil {
		t.Fatal("损坏文件 Load 应报错")
	}
	if s == nil {
		t.Fatal("损坏时 Store 应可用（非 nil）")
	}
	entries, _ := os.ReadDir(dir)
	backups := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "history.json.broken-") {
			backups++
			if data, _ := os.ReadFile(filepath.Join(dir, e.Name())); string(data) != string(garbage) {
				t.Fatalf("备份内容 = %q", data)
			}
		}
	}
	if backups != 1 {
		t.Fatalf("损坏备份 %d 个, want 1", backups)
	}
	// Add 不覆盖坏文件，内存里保留并返回错误
	if err := s.Add("ls"); err == nil {
		t.Fatal("broken 时 Add 应报错")
	}
	if data, _ := os.ReadFile(path); string(data) != string(garbage) {
		t.Fatalf("坏文件被覆盖: %q", data)
	}
	if got := s.List(); !reflect.DeepEqual(got, []string{"ls"}) {
		t.Fatalf("内存 List = %v", got)
	}
}

func TestCapAndLoadTruncate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	cmds := make([]string, 0, 600)
	for i := range 600 {
		cmds = append(cmds, fmt.Sprintf("cmd-%d", i))
	}
	data, _ := json.Marshal(map[string][]string{"commands": cmds})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.List(); len(got) != MaxEntries || got[0] != "cmd-599" || got[MaxEntries-1] != "cmd-100" {
		t.Fatalf("Load 截断后 len=%d 首=%q 尾=%q", len(got), got[0], got[len(got)-1])
	}
	if err := s.Add("cmd-new"); err != nil {
		t.Fatal(err)
	}
	got := s.List()
	if len(got) != MaxEntries || got[0] != "cmd-new" || got[MaxEntries-1] != "cmd-101" {
		t.Fatalf("Add 后 len=%d 首=%q 尾=%q", len(got), got[0], got[len(got)-1])
	}
}

func TestConsecutiveDedupAndEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"ls", "ls", "  ls  ", "", "   ", "pwd", "ls"} {
		if err := s.Add(c); err != nil {
			t.Fatalf("Add %q: %v", c, err)
		}
	}
	if got, want := s.List(), []string{"ls", "pwd", "ls"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("List = %v, want %v", got, want)
	}
}

func TestAddPersistFailureKeepsMemory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sub")
	path := filepath.Join(dir, "history.json")
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	// 把目录换成普通文件，落盘必失败（root 也挡不住）
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Add("ls"); err == nil {
		t.Fatal("落盘失败 Add 应报错")
	}
	if got := s.List(); !reflect.DeepEqual(got, []string{"ls"}) {
		t.Fatalf("内存应保留: %v", got)
	}
}

func TestSuggestPriorityAndTiers(t *testing.T) {
	history := []string{"deploy-app --prod", "deploy-db", "ls -la"} // 最新在前
	quick := []string{"deploy-cache", "deploy-app --prod"}          // 与历史重复一条
	got := Suggest("deploy", history, quick, 0)
	want := []string{"deploy-app --prod", "deploy-db", "deploy-cache"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Suggest = %v, want %v", got, want)
	}
	// 前缀优先于包含：包含匹配的历史条目排在前缀匹配的快捷命令之后
	got = Suggest("app", []string{"deploy-app --prod"}, []string{"apple-tool"}, 0)
	want = []string{"apple-tool", "deploy-app --prod"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Suggest 包含层 = %v, want %v", got, want)
	}
	// 不分大小写
	got = Suggest("DEPLOY", history, nil, 0)
	if len(got) == 0 || got[0] != "deploy-app --prod" {
		t.Fatalf("Suggest 大小写 = %v", got)
	}
	// 内置词表兜底
	got = Suggest("docker p", nil, nil, 0)
	found := false
	for _, g := range got {
		if g == "docker ps" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Suggest 内置词表没给出 docker ps: %v", got)
	}
	if len(Common) < 50 {
		t.Fatalf("Common 只有 %d 条", len(Common))
	}
	if got := Suggest("cat", nil, nil, 1); len(got) != 1 || got[0] != "cat " {
		t.Fatalf("Suggest cat = %q, want [\"cat \"]", got)
	}
}

func TestSuggestExcludeExactDedupLimitEmpty(t *testing.T) {
	if got := Suggest("   ", []string{"ls"}, nil, 0); got != nil {
		t.Fatalf("空 input = %v, want nil", got)
	}
	// 与 input 完全相同的排除，重复候选只出一次
	got := Suggest("ls", []string{"ls", "ls -la", "ls -la"}, []string{"ls -la", "lsblk"}, 0)
	for _, g := range got {
		if g == "ls" {
			t.Fatalf("完全相同未排除: %v", got)
		}
	}
	count := 0
	for _, g := range got {
		if g == "ls -la" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("ls -la 出现 %d 次: %v", count, got)
	}
	// limit 生效；limit<=0 用默认 8
	many := make([]string, 0, 20)
	for i := range 20 {
		many = append(many, fmt.Sprintf("zzcmd-%d", i))
	}
	if got := Suggest("zzcmd", many, nil, 3); len(got) != 3 {
		t.Fatalf("limit=3 给了 %d 条", len(got))
	}
	if got := Suggest("zzcmd", many, nil, 0); len(got) != 8 {
		t.Fatalf("默认 limit 给了 %d 条, want 8", len(got))
	}
}

func TestNavigator(t *testing.T) {
	empty := NewNavigator(nil)
	if _, ok := empty.Up("草稿"); ok {
		t.Fatal("空历史 Up 应返回 false")
	}
	if _, ok := empty.Down(); ok {
		t.Fatal("未导航 Down 应返回 false")
	}

	n := NewNavigator([]string{"newest", "middle", "oldest"})
	steps := []struct {
		got  string
		ok   bool
		want string
	}{
		{mustUp(t, n, "my draft"), true, "newest"},
		{mustUp(t, n, "newest"), true, "middle"},
		{mustUp(t, n, "middle"), true, "oldest"},
		{mustUp(t, n, "oldest"), true, "oldest"}, // 到头停在最旧
	}
	for _, s := range steps {
		if s.got != s.want || !s.ok {
			t.Fatalf("Up = %q,%v want %q", s.got, s.ok, s.want)
		}
	}
	if got, ok := n.Down(); !ok || got != "middle" {
		t.Fatalf("Down = %q,%v", got, ok)
	}
	if got, ok := n.Down(); !ok || got != "newest" {
		t.Fatalf("Down = %q,%v", got, ok)
	}
	if got, ok := n.Down(); !ok || got != "my draft" { // 越过最新恢复草稿
		t.Fatalf("Down 恢复草稿 = %q,%v", got, ok)
	}
	if _, ok := n.Down(); ok {
		t.Fatal("回到草稿后 Down 应返回 false")
	}
	// Reset 后重新导航，草稿重新保存
	mustUp(t, n, "draft2")
	n.Reset()
	if _, ok := n.Down(); ok {
		t.Fatal("Reset 后 Down 应返回 false")
	}
	if got := mustUp(t, n, "draft3"); got != "newest" {
		t.Fatalf("Reset 后 Up = %q", got)
	}
	if got, ok := n.Down(); !ok || got != "draft3" {
		t.Fatalf("Reset 后草稿 = %q,%v, want draft3", got, ok)
	}
}

func mustUp(t *testing.T, n *Navigator, current string) string {
	t.Helper()
	got, ok := n.Up(current)
	if !ok {
		t.Fatalf("Up(%q) ok=false", current)
	}
	return got
}

func TestSensitiveNotPersisted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Add("ls -la")
	s.Add("curl -H 'Authorization: Bearer abc123' https://example.com")
	s.Add("export TOKEN=secretvalue")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "abc123") || strings.Contains(string(data), "secretvalue") {
		t.Fatalf("敏感命令不应落盘: %s", data)
	}
	if !strings.Contains(string(data), "ls -la") {
		t.Fatalf("普通命令应落盘: %s", data)
	}
}
