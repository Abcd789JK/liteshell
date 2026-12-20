package keyfile

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func genKey(t *testing.T, passphrase string) []byte {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var block *pem.Block
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(priv, "")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(block)
}

func TestParsePlain(t *testing.T) {
	info, err := ParseBytes(genKey(t, ""), "")
	if err != nil {
		t.Fatal(err)
	}
	if info.Type != "ssh-ed25519" || !strings.HasPrefix(info.Fingerprint, "SHA256:") {
		t.Fatalf("info=%+v", info)
	}
}

func TestParseEncrypted(t *testing.T) {
	pem := genKey(t, "口令123")
	if _, err := ParseBytes(pem, ""); !errors.Is(err, ErrPassphraseNeeded) {
		t.Fatalf("没口令应报 ErrPassphraseNeeded: %v", err)
	}
	if _, err := ParseBytes(pem, "错的"); err == nil || !strings.Contains(err.Error(), "口令不对") {
		t.Fatalf("口令错应明说: %v", err)
	}
	info, err := ParseBytes(pem, "口令123")
	if err != nil || info.Type != "ssh-ed25519" {
		t.Fatalf("info=%+v err=%v", info, err)
	}
}

func TestParseGarbageAndFile(t *testing.T) {
	if _, err := ParseBytes([]byte("不是私钥"), ""); err == nil {
		t.Fatal("垃圾内容应报错")
	}
	path := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, genKey(t, ""), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(path, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(path+"不存在", ""); err == nil {
		t.Fatal("文件不存在应报错")
	}
}
