// Package knownhosts 存主机密钥指纹，首次确认、变了由用户确认是否更新。
package knownhosts

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sync"

	"github.com/Abcd789JK/liteshell/internal/configfile"
)

// Status 是指纹核对结果。
type Status int

const (
	Unknown Status = iota
	Match
	Mismatch
)

var (
	// ErrRejected 是用户拒绝了首次连接的主机密钥。
	ErrRejected = errors.New("已取消连接")
	// ErrMismatch 是主机密钥和保存的对不上，且用户没有确认更新。
	ErrMismatch = errors.New("主机密钥变了，已拒绝连接")
)

// Store 是 known_hosts 文件，host:port 到 SHA256 指纹的映射。
type Store struct {
	path   string
	mu     sync.Mutex
	keys   map[string]string
	extra  map[string]json.RawMessage // 读不懂的条目原文，写回时带上
	broken bool                       // Load 失败过：拒绝 Record 覆盖坏文件
}

// New 建一个指向 path 的 Store，文件还不存在也能用。
func New(path string) *Store {
	return &Store{path: path, keys: map[string]string{}}
}

// Load 读指纹；不存在不算错，坏了备份再报错，非字符串条目只保留原文不核对。
func (s *Store) Load() error {
	data, err := configfile.ReadLimited(s.path, 4<<20)
	if errors.Is(err, fs.ErrNotExist) {
		s.mu.Lock()
		s.keys, s.extra, s.broken = map[string]string{}, nil, false
		s.mu.Unlock()
		return nil
	}
	if err != nil {
		s.mu.Lock()
		s.keys, s.extra, s.broken = map[string]string{}, nil, true
		s.mu.Unlock()
		return err
	}
	keys, extra, err := parseKeys(data)
	if err != nil {
		s.mu.Lock()
		s.keys, s.extra, s.broken = map[string]string{}, nil, true
		s.mu.Unlock()
		return configfile.WithBrokenBackup(s.path, data, fmt.Errorf("known_hosts 文件坏了: %w", err))
	}
	s.mu.Lock()
	s.keys, s.extra, s.broken = keys, extra, false
	s.mu.Unlock()
	return nil
}

func parseKeys(data []byte) (map[string]string, map[string]json.RawMessage, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, nil, err
	}
	keys := map[string]string{}
	extra := map[string]json.RawMessage{}
	for host, v := range raw {
		var fp string
		if trimmed := bytes.TrimSpace(v); len(trimmed) > 0 && trimmed[0] == '"' && json.Unmarshal(v, &fp) == nil {
			keys[host] = fp
		} else {
			extra[host] = v
		}
	}
	return keys, extra, nil
}

// Check 核对指纹，不写文件。
func (s *Store) Check(hostport, fingerprint string) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	saved, ok := s.keys[hostport]
	switch {
	case !ok:
		return Unknown
	case saved == fingerprint:
		return Match
	default:
		return Mismatch
	}
}

// Saved 返回已保存的指纹（变更警告弹窗显示旧指纹用）。
func (s *Store) Saved(hostport string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fp, ok := s.keys[hostport]
	return fp, ok
}

// Record 保存指纹并原子落盘。CAS 语义：磁盘上已有不同指纹返回
// ErrMismatch 不覆写（两连接同未知主机后确认者被拒）；写前重读磁盘
// 合并，多实例各写不同主机不互相丢。confirm 弹窗期间不持锁。
func (s *Store) Record(hostport, fingerprint string) error {
	return s.update(func(keys map[string]string) (bool, error) {
		if saved, ok := keys[hostport]; ok {
			if saved != fingerprint {
				return false, ErrMismatch
			}
			return false, nil
		}
		keys[hostport] = fingerprint
		return true, nil
	})
}

// Replace 把用户在弹窗里看到的旧指纹换成新指纹并原子落盘。
// 磁盘上已是新指纹直接放行；已变成第三个指纹则拒绝，避免盖掉刚更新的记录。
func (s *Store) Replace(hostport, oldFingerprint, fingerprint string) error {
	return s.update(func(keys map[string]string) (bool, error) {
		saved, ok := keys[hostport]
		switch {
		case ok && saved == fingerprint:
			return false, nil
		case !ok || saved != oldFingerprint:
			return false, ErrMismatch
		}
		keys[hostport] = fingerprint
		return true, nil
	})
}

// update 写前重读磁盘合并，多实例各写不同主机不互相丢；
// apply 返回是否需要落盘。弹窗确认期间不持锁，落盘才进这里。
func (s *Store) update(apply func(keys map[string]string) (bool, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := configfile.Lock(s.path)
	if err != nil {
		return err
	}
	defer unlock()
	if s.broken {
		return errors.New("known_hosts 文件是坏的，修好或删掉它再连接（原文件未覆盖）")
	}
	keys := map[string]string{}
	extra := map[string]json.RawMessage{}
	data, err := configfile.ReadLimited(s.path, 4<<20)
	switch {
	case err == nil:
		var perr error
		keys, extra, perr = parseKeys(data)
		if perr != nil {
			s.keys, s.extra, s.broken = map[string]string{}, nil, true
			return configfile.WithBrokenBackup(s.path, data, fmt.Errorf("known_hosts 文件坏了: %w", perr))
		}
	case errors.Is(err, fs.ErrNotExist):
		// 文件被外部删：以磁盘为准，不复活内存里的旧条目。
	default:
		return err
	}
	changed, err := apply(keys)
	if err != nil || !changed {
		s.keys, s.extra = keys, extra
		return err
	}
	merged := make(map[string]json.RawMessage, len(extra)+len(keys))
	for host, v := range extra {
		merged[host] = v
	}
	for host, fp := range keys {
		merged[host], _ = json.Marshal(fp)
		delete(extra, host)
	}
	out, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return err
	}
	if err := configfile.WriteAtomicHeld(s.path, append(out, '\n')); err != nil {
		return err
	}
	s.keys, s.extra = keys, extra
	return nil
}

// Verify 核对指纹：对上放行，第一次问 confirm 后保存，变了返回 ErrMismatch 交上层问用户。
func (s *Store) Verify(hostport, fingerprint string, confirm func(hostport, fingerprint string) bool) error {
	if err := s.Load(); err != nil { // 外部改坏指纹文件后拒绝，不靠内存旧信任放行
		return err
	}
	switch s.Check(hostport, fingerprint) {
	case Match:
		return nil
	case Mismatch:
		return ErrMismatch
	default:
		if !confirm(hostport, fingerprint) {
			return ErrRejected
		}
		return s.Record(hostport, fingerprint)
	}
}
