package app

import (
	"net"
	"sync"
	"testing"

	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/pkg/sftp"
)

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

// 后台操作捕获客户端后与关闭并发：不竞态、不空指针，
// 关闭后取不到客户端，在途列目录序号被作废。
func TestFilesClientConcurrentClose(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	server := sftp.NewRequestServer(serverConn, sftp.InMemHandler())
	go server.Serve()
	defer server.Close()
	raw, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		t.Fatal(err)
	}
	tab := &tab{files: files.Wrap(raw)}
	seq := tab.fileSeq.Load()
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				if fc := tab.filesClient(); fc != nil {
					fc.Exists("/nope")
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		tab.closeFiles()
	}()
	wg.Wait()
	if tab.filesClient() != nil {
		t.Fatal("关闭后不应再取到客户端")
	}
	if tab.fileSeq.Load() == seq {
		t.Fatal("关闭应作废在途列目录序号")
	}
}
