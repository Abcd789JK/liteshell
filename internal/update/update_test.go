package update

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestNewer(t *testing.T) {
	cases := []struct {
		cur, lat string
		want     bool
	}{
		{"0.2.0", "v0.2.1", true},
		{"0.2.0", "v0.2.0", false},
		{"0.2.0", "v0.1.9", false},
		{"0.2.0", "v1.0.0", true},
		{"0.9.9", "v0.10.0", true},
		{"bad", "v1.0.0", false},
		{"0.2.0", "nightly", false},
	}
	for _, c := range cases {
		if got := Newer(c.cur, c.lat); got != c.want {
			t.Errorf("Newer(%q,%q)=%v want %v", c.cur, c.lat, got, c.want)
		}
	}
}

func TestPickAssets(t *testing.T) {
	assets := []Asset{
		{Name: "liteshell-0.3.0-windows-amd64.zip"},
		{Name: "liteshell-0.3.0-windows-amd64.zip.sha256"},
		{Name: "liteshell-0.3.0-windows-amd64-setup.exe"},
		{Name: "liteshell-0.3.0-macos-universal.dmg"},
		{Name: "liteshell-0.3.0-linux-amd64.tar.gz"},
	}
	win := PickAssets("windows", assets)
	if len(win) != 2 || win[0].Name != "liteshell-0.3.0-windows-amd64.zip" {
		t.Fatalf("windows pick = %+v", win)
	}
	if got := PickAssets("darwin", assets); len(got) != 1 {
		t.Fatalf("darwin pick = %+v", got)
	}
	if got := PickAssets("linux", assets); len(got) != 1 {
		t.Fatalf("linux pick = %+v", got)
	}
	if _, ok := SHAAsset(assets, "liteshell-0.3.0-windows-amd64.zip"); !ok {
		t.Fatal("sha asset not found")
	}
}

func TestVerifySHA256(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pkg.zip")
	data := []byte("fake package")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	good := hex.EncodeToString(sum[:]) + "  pkg.zip\n"
	if err := VerifySHA256(path, good); err != nil {
		t.Fatalf("good sha rejected: %v", err)
	}
	if err := VerifySHA256(path, "0000  pkg.zip"); err == nil {
		t.Fatal("bad sha accepted")
	}
}
