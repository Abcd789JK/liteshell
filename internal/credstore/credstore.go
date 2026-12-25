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

// 绑定格式 v2:<端点哈希>:<密码>；旧版无前缀条目照常可用，
// 下次保存/手输保存时升级成绑定格式。
const boundPrefix = "v2:"

func endpointHash(endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint))
	return hex.EncodeToString(sum[:8])
}

// BindValue 把密码绑到端点身份（host:port:user 等）上存。
func BindValue(endpoint, password string) string {
	return boundPrefix + endpointHash(endpoint) + ":" + password
}

// UnbindValue 解绑定值；端点对不上返回 ErrEndpointMismatch，
// 旧版无前缀原样返回。
func UnbindValue(endpoint, stored string) (string, error) {
	if !strings.HasPrefix(stored, boundPrefix) {
		return stored, nil
	}
	rest := stored[len(boundPrefix):]
	hash, pw, ok := strings.Cut(rest, ":")
	if !ok || hash != endpointHash(endpoint) {
		return "", ErrEndpointMismatch
	}
	return pw, nil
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
