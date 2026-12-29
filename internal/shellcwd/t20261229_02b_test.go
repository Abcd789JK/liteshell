package shellcwd

import (
	"encoding/hex"
	"testing"
)

func TestParseDeletedSkippedAndHexCwd(t *testing.T) {
	enc := func(s string) string { return "hex:" + hex.EncodeToString([]byte(s+"\n")) }
	out := "SELF 300\n" +
		"200\t" + stat(200, "bash", 100, 200, 34816) + "\t" + enc("/gone (deleted)") + "\n" +
		"201\t" + stat(201, "bash", 100, 201, 34817) + "\t" + enc(" /tmp/a b\tc ") + "\n" +
		"300\t" + stat(300, "sh", 100, 100, 0) + "\t/root\n"
	cands := Parse(out)
	if len(cands) != 1 || cands[0].PID != 201 {
		t.Fatalf("deleted 应跳过: %+v", cands)
	}
	if cands[0].Cwd != " /tmp/a b\tc " {
		t.Fatalf("hex cwd 往返不保真: %q", cands[0].Cwd)
	}
}
