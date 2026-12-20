package main

import (
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
)

func TestFindStatusText(t *testing.T) {
	cases := []struct {
		st    terminal.SearchStatus
		query string
		want  string
	}{
		{terminal.SearchStatus{}, "", ""},
		{terminal.SearchStatus{Searching: true}, "err", "查找中…"},
		{terminal.SearchStatus{}, "err", "无匹配"},
		{terminal.SearchStatus{Total: 5, Selected: 2}, "err", "2 / 5"},
		{terminal.SearchStatus{Total: 5, Selected: 2, Searching: true}, "err", "2 / 5 …"},
	}
	for _, c := range cases {
		if got := findStatusText(c.st, c.query); got != c.want {
			t.Errorf("findStatusText(%+v,%q)=%q want %q", c.st, c.query, got, c.want)
		}
	}
}
