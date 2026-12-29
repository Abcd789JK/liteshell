package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCloneAndSanitizeNoSharedMutation(t *testing.T) {
	s := Default()
	s.RecentConnections = []string{"a", "a", "b"}
	s.FileColumnWidths = map[string]float32{"name": 99999, "bogus": 1}
	cp := s.Clone()
	cp.RecentConnections[0] = "z"
	cp.FileColumnWidths["name"] = 1
	if s.RecentConnections[0] != "a" || s.FileColumnWidths["name"] != 99999 {
		t.Fatal("Clone 不独立")
	}
	shared := s.RecentConnections
	sharedMap := s.FileColumnWidths
	s.Sanitize()
	if shared[1] != "a" {
		t.Fatalf("Sanitize 改了共享切片: %v", shared)
	}
	if _, ok := sharedMap["bogus"]; !ok {
		t.Fatal("Sanitize 改了共享 map")
	}
	if len(s.RecentConnections) != 2 {
		t.Fatalf("去重后: %v", s.RecentConnections)
	}
}

func TestSaveSanitizesCopyOnly(t *testing.T) {
	s := Default()
	s.TerminalFontSize = 999
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := s.Save(path); err != nil {
		t.Fatal(err)
	}
	if s.TerminalFontSize != 999 {
		t.Fatal("Save 不应改原件")
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "999") {
		t.Fatalf("落盘未净化: %s", data)
	}
}
