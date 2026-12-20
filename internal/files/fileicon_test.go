package files

import (
	"os"
	"testing"
)

func TestIconCategory(t *testing.T) {
	cases := []struct {
		name string
		dir  bool
		mode os.FileMode
		want string
	}{
		{"app", true, 0o755 | os.ModeDir, "folder"},
		{"config.yaml", false, 0o644, "config"},
		{"docker-compose.yml", false, 0o644, "config"},
		{"app.json", false, 0o644, "config"},
		{".env", false, 0o600, "config"},
		{"install.sh", false, 0o755, "script"},
		{"main.go", false, 0o644, "code"},
		{"app.py", false, 0o644, "code"},
		{"index.html", false, 0o644, "code"},
		{"backup.tar.gz", false, 0o600, "archive"},
		{"pkg.zip", false, 0o644, "archive"},
		{"photo.PNG", false, 0o644, "image"},
		{"notes.md", false, 0o644, "doc"},
		{"readme.txt", false, 0o644, "doc"},
		{"server.log", false, 0o644, "log"},
		{"id_ed25519", false, 0o600, "key"},
		{"cert.pem", false, 0o644, "key"},
		{"runme", false, 0o755, "exec"},
		{"data.bin", false, 0o644, "file"},
		{"Makefile", false, 0o644, "code"},
		{"Dockerfile", false, 0o644, "config"},
	}
	for _, c := range cases {
		if got := IconCategory(c.name, c.dir, c.mode); got != c.want {
			t.Errorf("IconCategory(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}
