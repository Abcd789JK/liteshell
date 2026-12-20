package textfold

import "testing"

func TestFold(t *testing.T) {
	if !ContainsFold("Nginx-Config.YAML", "config") || ContainsFold("abc", "abd") {
		t.Error("ContainsFold ASCII")
	}
	if !ContainsFold("配置文件.TXT", "配置") || !ContainsFold("Äpfel", "äpf") {
		t.Error("ContainsFold 非 ASCII")
	}
	if !HasPrefixFold("Docker PS", "docker") || HasPrefixFold("docker", "dockers") {
		t.Error("HasPrefixFold")
	}
	if Lower("already-lower_1.txt") != "already-lower_1.txt" || Lower("AbC") != "abc" {
		t.Error("Lower")
	}
}
