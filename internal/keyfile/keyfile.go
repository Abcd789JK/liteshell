// Package keyfile 解析私钥文件，拿类型和指纹给密钥管理显示。
package keyfile

import (
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/crypto/ssh"
)

// Info 是一把私钥的公开信息。
type Info struct {
	Type        string // 如 ssh-ed25519、ssh-rsa
	Fingerprint string // SHA256 指纹
}

// ErrPassphraseNeeded 私钥加密了但没给口令。
var ErrPassphraseNeeded = errors.New("这把私钥有口令，填上口令再登记")

// Parse 读私钥文件并解析；口令不对或文件不是私钥都报错说明。
func Parse(path, passphrase string) (Info, error) {
	f, err := os.Open(path)
	if err != nil {
		return Info{}, fmt.Errorf("读私钥文件: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err == nil && len(data) > 1<<20 {
		err = fmt.Errorf("私钥文件太大")
	}
	if err != nil {
		return Info{}, fmt.Errorf("读私钥文件: %w", err)
	}
	return ParseBytes(data, passphrase)
}

// ParseBytes 同 Parse，输入是私钥内容。
func ParseBytes(data []byte, passphrase string) (Info, error) {
	var signer ssh.Signer
	var err error
	if passphrase == "" {
		signer, err = ssh.ParsePrivateKey(data)
		var missing *ssh.PassphraseMissingError
		if errors.As(err, &missing) {
			return Info{}, ErrPassphraseNeeded
		}
	} else {
		signer, err = ssh.ParsePrivateKeyWithPassphrase(data, []byte(passphrase))
		if err != nil {
			// 口令不对和格式不对要分开说；先无口令试一次，
			// 是加密私钥就说明多半是口令错了。
			var missing *ssh.PassphraseMissingError
			if _, plainErr := ssh.ParsePrivateKey(data); errors.As(plainErr, &missing) {
				return Info{}, errors.New("私钥口令不对")
			}
		}
	}
	if err != nil {
		return Info{}, fmt.Errorf("不是能用的私钥: %w", err)
	}
	pub := signer.PublicKey()
	return Info{Type: pub.Type(), Fingerprint: ssh.FingerprintSHA256(pub)}, nil
}
