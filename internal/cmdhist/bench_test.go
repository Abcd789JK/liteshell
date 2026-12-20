package cmdhist

import (
	"fmt"
	"testing"
)

func BenchmarkSuggest(b *testing.B) {
	history := make([]string, 500)
	for i := range history {
		history[i] = fmt.Sprintf("docker ps -a --filter name=app%d", i)
	}
	quick := make([]string, 100)
	for i := range quick {
		quick[i] = fmt.Sprintf("systemctl restart service%d", i)
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = Suggest("docker", history, quick, 8)
		_ = Suggest("restart", history, quick, 8) // 包含匹配，走完全部候选
	}
}
