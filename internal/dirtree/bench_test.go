package dirtree

import (
	"fmt"
	"testing"
)

func benchTree() *Tree {
	t := New(true)
	root := make([]string, 50)
	for i := range root {
		root[i] = fmt.Sprintf("dir%02d", i)
	}
	t.SetChildren("/", root)
	for _, d := range root {
		kids := make([]string, 20)
		for i := range kids {
			kids[i] = fmt.Sprintf("sub%02d", i)
		}
		t.SetChildren("/"+d, kids)
		t.Toggle("/" + d)
	}
	return t
}

func BenchmarkRows(b *testing.B) {
	t := benchTree() // 1051 行可见
	b.ReportAllocs()
	for b.Loop() {
		_ = t.Rows()
	}
}

func BenchmarkSetChildren(b *testing.B) {
	names := make([]string, 1000)
	for i := range names {
		names[i] = fmt.Sprintf("Dir-%04d", (i*7919)%1000)
	}
	b.ReportAllocs()
	for b.Loop() {
		t := New(true)
		t.SetChildren("/var/lib", names)
	}
}
