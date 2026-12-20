package sshconn

import (
	"errors"
	"testing"
	"time"
)

func TestConfigTimeout(t *testing.T) {
	if got := (Config{}).timeout(); got != 15*time.Second {
		t.Errorf("未设超时应 15s，实际 %v", got)
	}
	if got := (Config{Timeout: -time.Second}).timeout(); got != 15*time.Second {
		t.Errorf("负超时应 15s，实际 %v", got)
	}
	if got := (Config{Timeout: 3 * time.Second}).timeout(); got != 3*time.Second {
		t.Errorf("自定义超时 = %v", got)
	}
}

func TestKeepaliveLoopStopsOnDone(t *testing.T) {
	done := make(chan struct{})
	sent := make(chan struct{}, 16)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		keepaliveLoop(done, time.Millisecond, func() error {
			sent <- struct{}{}
			return nil
		})
	}()
	for range 2 { // 至少发过两次
		select {
		case <-sent:
		case <-time.After(2 * time.Second):
			t.Fatal("保活没按间隔发送")
		}
	}
	close(done)
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("done 关闭后保活 goroutine 没退出")
	}
}

func TestKeepaliveLoopStopsOnError(t *testing.T) {
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		keepaliveLoop(make(chan struct{}), time.Millisecond, func() error {
			return errors.New("连接已断")
		})
	}()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("发送失败后保活 goroutine 没退出")
	}
}

func TestSessionCloseIdempotent(t *testing.T) {
	s := &Session{done: make(chan struct{})}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil { // 重复 Close 不能 panic（done 只关一次）
		t.Fatal(err)
	}
	select {
	case <-s.done:
	default:
		t.Error("Close 应关闭 done 停保活")
	}
	empty := &Session{} // 没开保活、没连上就关
	if err := empty.Close(); err != nil {
		t.Fatal(err)
	}
	if err := empty.Close(); err != nil {
		t.Fatal(err)
	}
}
