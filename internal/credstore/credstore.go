// Package credstore 把连接密码存系统凭据库，绝不回退明文落盘。
package credstore

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/zalando/go-keyring"
)

const service = "LiteShell"

// ErrNotFound 是系统凭据库里没有这条连接的密码。
var ErrNotFound = errors.New("系统凭据库里没有保存的密码")

// ErrEndpointMismatch 凭据绑定的端点与当前连接不一致（改主机后
// 崩溃在写凭据与写配置之间等）：拒绝使用，防新密码发给旧主机。
var ErrEndpointMismatch = errors.New("保存的密码与当前主机不匹配")

// 绑定格式：新写 v2b:<端点哈希>:<密码>（b=bound，明确标记，
// 与用户密码撞格式的概率可忽略）；旧版绑定 v2:<哈希>:<密码>
// 仍读。无前缀旧条目照常可用——旧无绑定放行是迁移取舍：
// 当时没绑端点，拒绝会让所有老用户密码失效，只能下次保存时
// 升级成 v2b 绑定。
//
// 旧密码误判残留：旧版明文密码若恰好长得像 v2:<16位hex>:...
// 会被当绑定值，哈希对不上就报端点不匹配（fail-closed，不把
// 密码发给可能错的主机）；哈希段不是 16 位 hex 的 v2: 开头
// 密码已能区分、按原文放行。用户重输一次密码即升级 v2b 消除。
const (
	boundPrefix    = "v2b:"
	oldBoundPrefix = "v2:"
)

func endpointHash(endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint))
	return hex.EncodeToString(sum[:8])
}

// BindValue 把密码绑到端点身份（host:port:user 等）上存。
func BindValue(endpoint, password string) string {
	return boundPrefix + endpointHash(endpoint) + ":" + password
}

func isHashSegment(s string) bool {
	if len(s) != 16 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// UnbindValue 解绑定值；端点对不上返回 ErrEndpointMismatch，
// 旧版无前缀（及能区分的 v2: 开头旧密码）原样返回。
func UnbindValue(endpoint, stored string) (string, error) {
	for _, prefix := range []string{boundPrefix, oldBoundPrefix} {
		if !strings.HasPrefix(stored, prefix) {
			continue
		}
		hash, pw, ok := strings.Cut(stored[len(prefix):], ":")
		if !ok || !isHashSegment(hash) {
			if prefix == oldBoundPrefix {
				return stored, nil // 不是绑定格式，是旧密码原文
			}
			return "", ErrEndpointMismatch
		}
		if hash != endpointHash(endpoint) {
			return "", ErrEndpointMismatch
		}
		return pw, nil
	}
	return stored, nil
}

// SetBound 保存绑定端点的连接密码。
func SetBound(connID, endpoint, password string) error {
	return Set(connID, BindValue(endpoint, password))
}

// GetBound 取连接密码并核对端点绑定。
func GetBound(connID, endpoint string) (string, error) {
	pw, err := Get(connID)
	if err != nil {
		return "", err
	}
	return UnbindValue(endpoint, pw)
}

// SetProxyBound 保存绑定代理端点的代理密码。
func SetProxyBound(connID, endpoint, password string) error {
	return SetProxyPassword(connID, BindValue(endpoint, password))
}

// GetProxyBound 取代理密码并核对代理端点绑定。
func GetProxyBound(connID, endpoint string) (string, error) {
	pw, err := GetProxyPassword(connID)
	if err != nil {
		return "", err
	}
	return UnbindValue(endpoint, pw)
}

// Set 按连接 ID 保存密码。
func Set(connID, password string) error {
	return keyring.Set(service, connID, password)
}

// Get 按连接 ID 取密码，没有返回 ErrNotFound。
func Get(connID string) (string, error) {
	pw, err := keyring.Get(service, connID)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	return pw, err
}

// Delete 删连接的密码条目，没有也不算错。
func Delete(connID string) error {
	err := keyring.Delete(service, connID)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// 私钥口令按登记 ID 存，和连接密码分开命名。
func keyAccount(keyID string) string { return "key:" + keyID }

// SetKeyPassphrase 保存登记私钥的口令。
func SetKeyPassphrase(keyID, passphrase string) error {
	return keyring.Set(service, keyAccount(keyID), passphrase)
}

// GetKeyPassphrase 取登记私钥的口令，没有返回 ErrNotFound。
func GetKeyPassphrase(keyID string) (string, error) {
	pw, err := keyring.Get(service, keyAccount(keyID))
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	return pw, err
}

// DeleteKeyPassphrase 删登记私钥的口令条目，没有也不算错。
func DeleteKeyPassphrase(keyID string) error {
	err := keyring.Delete(service, keyAccount(keyID))
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// 代理密码按连接 ID 存，键加后缀和连接密码区分。
func proxyAccount(connID string) string { return connID + ":proxy" }

// SetProxyPassword 保存连接的代理密码。
func SetProxyPassword(connID, password string) error {
	return keyring.Set(service, proxyAccount(connID), password)
}

// GetProxyPassword 取连接的代理密码，没有返回 ErrNotFound。
func GetProxyPassword(connID string) (string, error) {
	pw, err := keyring.Get(service, proxyAccount(connID))
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	return pw, err
}

// DeleteProxyPassword 删连接的代理密码条目，没有也不算错。
func DeleteProxyPassword(connID string) error {
	err := keyring.Delete(service, proxyAccount(connID))
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}
