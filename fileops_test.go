package main

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

// makeArchive 按条目造 tar.gz，返回路径。
func makeArchive(t *testing.T, entries []tar.Header) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "a.tar.gz")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, hdr := range entries {
		h := hdr
		if h.Typeflag == tar.TypeReg {
			h.Size = 1
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte("x"))
		}
	}
	tw.Close()
	gz.Close()
	f.Close()
	return p
}

func TestCheckArchiveEntries(t *testing.T) {
	safe := makeArchive(t, []tar.Header{
		{Name: "app/", Typeflag: tar.TypeDir},
		{Name: "app/main.txt", Typeflag: tar.TypeReg},
		{Name: "app/link", Typeflag: tar.TypeSymlink, Linkname: "main.txt"},
	})
	if err := checkArchiveEntries(safe); err != nil {
		t.Errorf("安全包被拒: %v", err)
	}
	bad := map[string][]tar.Header{
		"绝对链接": {
			{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/cron.d"},
			{Name: "link/evil", Typeflag: tar.TypeReg},
		},
		"相对越界链接": {
			{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "../outside"},
		},
		"链接下文件": {
			{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "sub"},
			{Name: "link/evil", Typeflag: tar.TypeReg},
		},
		"硬链接越界": {
			{Name: "hard", Typeflag: tar.TypeLink, Linkname: "/etc/passwd"},
		},
		"设备文件": {
			{Name: "dev0", Typeflag: tar.TypeChar},
		},
		"越界路径": {
			{Name: "../evil", Typeflag: tar.TypeReg},
		},
	}
	for name, entries := range bad {
		if err := checkArchiveEntries(makeArchive(t, entries)); err == nil {
			t.Errorf("%s 应被拒绝", name)
		}
	}
}
