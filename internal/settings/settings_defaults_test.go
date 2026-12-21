package settings

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

func marshalKeys(t *testing.T, s Settings) (map[string]json.RawMessage, []string) {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("Marshal 结果不是对象: %s", data)
	}
	keys := make([]string, 0, len(got))
	for k := range got {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return got, keys
}

func TestNewFieldDefaults(t *testing.T) {
	d := Default()
	if d.TerminalFontFamily != "" ||
		d.CursorStyle != CursorBlock || d.ScrollbackLines != 5000 ||
		d.CopyOnSelect || d.RightClickPaste || d.ConnectTimeoutSec != 15 ||
		d.KeepaliveSec != 30 || d.AutoReconnect || d.MonitorProcRows != 5 ||
		d.HistoryPoints != 60 || !d.ShowHiddenFiles || d.DownloadDir != DefaultDownloadDir() ||
		d.TransferNotify {
		t.Errorf("new defaults = %+v", d)
	}
}

func TestMarshalAllDefaultOnlyWindow(t *testing.T) {
	_, keys := marshalKeys(t, Default())
	if !reflect.DeepEqual(keys, []string{"window"}) {
		t.Errorf("全默认只应剩 window，实际 %v", keys)
	}
}

func TestMarshalOneChangeOneKey(t *testing.T) {
	s := Default()
	s.Theme = ThemeDark
	got, keys := marshalKeys(t, s)
	if !reflect.DeepEqual(keys, []string{"theme", "window"}) {
		t.Fatalf("改一项只多该键，实际 %v", keys)
	}
	if string(got["theme"]) != `"dark"` {
		t.Errorf("theme = %s", got["theme"])
	}
	// recent/closeConnWindow 照常写，不受默认省略影响
	s.TouchRecent("server-1")
	off := false
	s.CloseConnWindow = &off
	_, keys = marshalKeys(t, s)
	want := []string{"closeConnWindow", "recentConnections", "theme", "window"}
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("keys = %v, want %v", keys, want)
	}
}

func TestMarshalFalseValuesWritten(t *testing.T) {
	// 默认 true 的三项写 false 必须出现在文件里，否则 Load 会读回 true
	s := Default()
	s.FollowCd = false
	s.DangerConfirm = false
	s.ShowHiddenFiles = false
	got, keys := marshalKeys(t, s)
	want := []string{"dangerConfirm", "followCd", "showHiddenFiles", "window"}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys = %v, want %v", keys, want)
	}
	for _, k := range want[:3] {
		if string(got[k]) != "false" {
			t.Errorf("%s = %s, want false", k, got[k])
		}
	}
}

func TestMarshalUnknownFieldsKept(t *testing.T) {
	s := Default()
	raw := `{"futureTop":{"a":1},"density":"loose"}` // density 是已去掉的旧设置
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	got, keys := marshalKeys(t, s)
	want := []string{"futureTop", "window"} // density 不再写回
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys = %v, want %v", keys, want)
	}
	if compact(got["futureTop"]) != `{"a":1}` {
		t.Errorf("未知字段没保留: %s", got["futureTop"])
	}
	// 未知字段往返再往返不丢、不重复
	s2 := Default()
	data, _ := json.Marshal(s)
	if err := json.Unmarshal(data, &s2); err != nil {
		t.Fatal(err)
	}
	got, keys = marshalKeys(t, s2)
	if !reflect.DeepEqual(keys, want) || compact(got["futureTop"]) != `{"a":1}` {
		t.Errorf("二次往返 keys=%v futureTop=%s", keys, got["futureTop"])
	}
}

func TestLoadNewFieldsPartialAndSanitize(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	raw := `{"density":"bogus","cursorStyle":"bar","scrollbackLines":999999,` +
		`"connectTimeoutSec":1,"keepaliveSec":-5,"monitorProcRows":99,` +
		`"historyPoints":1,"showHiddenFiles":false,"copyOnSelect":true}`
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if s.CursorStyle != CursorBar ||
		s.ScrollbackLines != 50000 || s.ConnectTimeoutSec != 3 ||
		s.KeepaliveSec != 0 || s.MonitorProcRows != 15 || s.HistoryPoints != 30 ||
		s.ShowHiddenFiles || !s.CopyOnSelect {
		t.Errorf("sanitize = %+v", s)
	}
	// 没写的字段取默认
	if s.TerminalFontFamily != "" || s.DownloadDir != DefaultDownloadDir() || s.AutoReconnect ||
		s.RightClickPaste || s.TransferNotify || s.Theme != ThemeSystem {
		t.Errorf("缺失字段应取默认: %+v", s)
	}
	// 下限方向
	s.ScrollbackLines, s.ConnectTimeoutSec = 1, 999
	s.KeepaliveSec, s.MonitorProcRows, s.HistoryPoints = 9999, 1, 9999
	s.CursorStyle = "bogus"
	s.Sanitize()
	if s.ScrollbackLines != 500 || s.ConnectTimeoutSec != 120 ||
		s.KeepaliveSec != 600 || s.MonitorProcRows != 3 || s.HistoryPoints != 240 ||
		s.CursorStyle != CursorBlock {
		t.Errorf("sanitize bounds = %+v", s)
	}
}

func TestSaveLoadRoundTripNewFields(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	want := Default()
	want.TerminalFontFamily = "Consolas"
	want.CursorStyle = CursorUnderline
	want.ScrollbackLines = 20000
	want.CopyOnSelect = true
	want.RightClickPaste = true
	want.ConnectTimeoutSec = 30
	want.KeepaliveSec = 0 // 关，和默认 30 不同，必须写出
	want.AutoReconnect = true
	want.MonitorProcRows = 10
	want.HistoryPoints = 120
	want.ShowHiddenFiles = false
	want.DownloadDir = `D:\Downloads`
	want.TransferNotify = true
	if err := want.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("round trip got %+v err=%v", got, err)
	}
}
