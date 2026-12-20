package main

import "testing"

func TestDupUploadIndex(t *testing.T) {
	jobs := []uploadJob{
		{local: "/a/config.yaml", remote: "/root/config.yaml"},
		{local: "/a/app.log", remote: "/root/app.log"},
	}
	if got := dupUploadIndex(jobs, "/root/config.yaml"); got != 0 {
		t.Errorf("重名下标 = %d, want 0", got)
	}
	if got := dupUploadIndex(jobs, "/root/other.txt"); got != -1 {
		t.Errorf("无重名 = %d, want -1", got)
	}
	if got := dupUploadIndex(nil, "/root/config.yaml"); got != -1 {
		t.Errorf("空批 = %d, want -1", got)
	}
}
