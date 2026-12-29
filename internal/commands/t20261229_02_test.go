package commands

import "testing"

func TestNeedsConfirmNoVariationSelector(t *testing.T) {
	if !NeedsConfirm("⚠ 清理") {
		t.Fatal("无 FE0F 的 ⚠ 也应确认")
	}
}
