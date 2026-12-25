package transfers

import "testing"

func TestRestoreDedupOrderCap(t *testing.T) {
	r := New()
	for i := 0; i < 150; i++ {
		id := r.Start(Upload, "a", "a", "/a", 1)
		r.Finish(id, nil)
	}
	var restore []Record
	for i := int64(1000); i < 1150; i++ {
		restore = append(restore, Record{ID: i, Status: Done})
		restore = append(restore, Record{ID: i, Status: Done}) // 入参内重复
	}
	r.Restore(restore)
	list := r.List()
	if len(list) != 200 {
		t.Fatalf("总数应封顶 200，实得 %d", len(list))
	}
	seen := map[int64]bool{}
	for i, rec := range list {
		if seen[rec.ID] {
			t.Fatalf("ID 重复: %d", rec.ID)
		}
		seen[rec.ID] = true
		if i > 0 && list[i-1].ID < rec.ID {
			t.Fatal("应保持最新在前")
		}
	}
}
