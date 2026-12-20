// Package credstore 把连接密码存系统凭据库，绝不回退明文落盘。
package credstore

import (
	"errors"

	"github.com/zalando/go-keyring"
)

const service = "LiteShell"

// ErrNotFound 是系统凭据库里没有这条连接的密码。
var ErrNotFound = errors.New("系统凭据库里没有保存的密码")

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
