package files

import (
	"fmt"
	"testing"
	"time"
)

func benchEntries(n int) []Entry {
	out := make([]Entry, n)
	for i := range out {
		out[i] = Entry{
			Name:    fmt.Sprintf("File-%05d-Config.YAML", (i*7919)%n),
			Size:    int64((i * 104729) % 10000000),
			ModTime: time.Unix(int64(i*37%1000000), 0),
			IsDir:   i%10 == 0,
			Mode:    0o644,
		}
	}
	return out
}

func BenchmarkSortByName10k(b *testing.B) {
	base := benchEntries(10000)
	work := make([]Entry, len(base))
	b.ReportAllocs()
	for b.Loop() {
		copy(work, base)
		SortBy(work, SortName, false)
	}
}

func BenchmarkSortBySize10k(b *testing.B) {
	base := benchEntries(10000)
	work := make([]Entry, len(base))
	b.ReportAllocs()
	for b.Loop() {
		copy(work, base)
		SortBy(work, SortSize, true)
	}
}

func BenchmarkFilter10k(b *testing.B) {
	base := benchEntries(10000)
	b.ReportAllocs()
	for b.Loop() {
		_ = FilterEntries(base, "config")
	}
}
