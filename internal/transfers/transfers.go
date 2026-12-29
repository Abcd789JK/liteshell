// Package transfers 是传输页签的记录模型，与界面解耦，可从后台 goroutine 调用。
package transfers

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

// Direction 传输方向。
type Direction int

const (
	Upload Direction = iota
	Download
)

// Status 传输状态。
type Status int

const (
	Running Status = iota
	Done
	Failed
	Queued    // 排队中，还没轮到；放最后不改已有状态的数值
	Cancelled // 已取消，已传部分保留 .part 可续传
)

// Record 一条传输记录，文件夹递归传输算一条。
type Record struct {
	ID       int64
	Dir      Direction
	Name     string
	Local    string
	Remote   string
	Size     int64 // 总字节，未知为 0，进度回调可后补
	Done     int64
	Status   Status
	Err      string
	Note     string // 续传提示等附带说明
	Started  time.Time
	Finished time.Time
	Speed    float64 // 字节/秒：进行中是采样差平滑值，完成是平均速度
	// Cancellable 底层真能取消才为真；编辑器保存这类不可取消的
	// 不显示取消按钮，不伪装取消。
	Cancellable bool

	lastDone int64     // 上次采样已传字节（算速度用）
	lastAt   time.Time // 上次采样时刻
}

// Percent 完成百分比；排队中未开始、总量未知且未完成时返回 -1（界面按 Status 显示排队中）。
func (r Record) Percent() int {
	if r.Status == Done {
		return 100
	}
	if r.Status == Queued {
		return -1
	}
	if r.Size <= 0 {
		return -1
	}
	p := int(r.Done * 100 / r.Size)
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

// Registry 传输记录登记处，最新在前。
type Registry struct {
	mu      sync.Mutex
	seq     int64
	records []*Record
	now     func() time.Time
}

func New() *Registry { return &Registry{now: time.Now} }

// Start 登记一条进行中的传输，返回记录 id。
func (r *Registry) Start(dir Direction, name, local, remote string, size int64) int64 {
	return r.add(dir, name, local, remote, size, Running, true)
}

// StartUncancellable 登记一条不可取消的进行中传输（编辑器保存）。
func (r *Registry) StartUncancellable(dir Direction, name, local, remote string, size int64) int64 {
	return r.add(dir, name, local, remote, size, Running, false)
}

// StartQueued 登记一条排队中的传输，轮到时用 MarkRunning 转进行中。
func (r *Registry) StartQueued(dir Direction, name, local, remote string, size int64) int64 {
	return r.add(dir, name, local, remote, size, Queued, true)
}

func (r *Registry) add(dir Direction, name, local, remote string, size int64, status Status, cancellable bool) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	now := r.now()
	rec := &Record{ID: r.seq, Dir: dir, Name: name, Local: local,
		Remote: remote, Size: size, Status: status, Started: now, lastAt: now, Cancellable: cancellable}
	r.records = append([]*Record{rec}, r.records...)
	// 记录上限 200：超了淘汰最旧的已结束记录。
	for len(r.records) > 200 {
		idx := -1
		for i := len(r.records) - 1; i >= 0; i-- {
			if st := r.records[i].Status; st == Done || st == Failed || st == Cancelled {
				idx = i
				break
			}
		}
		if idx < 0 {
			break
		}
		r.records = append(r.records[:idx], r.records[idx+1:]...)
	}
	return rec.ID
}

// MarkRunning 把排队中的记录转进行中并刷新 Started；已是其他状态不动，返回是否转了。
func (r *Registry) MarkRunning(id int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.find(id)
	if rec == nil || rec.Status != Queued {
		return false
	}
	rec.Status = Running
	rec.Started = r.now()
	rec.lastDone, rec.lastAt = rec.Done, rec.Started
	return true
}

func (r *Registry) find(id int64) *Record {
	for _, rec := range r.records {
		if rec.ID == id {
			return rec
		}
	}
	return nil
}

// Progress 更新进度，total 大于 0 时一并更新总量（文件夹传输总量后到）。
func (r *Registry) Progress(id, done, total int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.find(id)
	if rec == nil || rec.Status != Running {
		return
	}
	// 速度：两次进度回调的采样差，间隔太短不算，指数平滑防抖。
	now := r.now()
	if dt := now.Sub(rec.lastAt).Seconds(); dt >= 0.2 && done >= rec.lastDone {
		inst := float64(done-rec.lastDone) / dt
		if rec.Speed > 0 {
			rec.Speed = rec.Speed*0.5 + inst*0.5
		} else {
			rec.Speed = inst
		}
		rec.lastDone, rec.lastAt = done, now
	}
	rec.Done = done
	if total > 0 {
		rec.Size = total
	}
}

// Finish 收尾：err 为 nil 算完成并补满进度，否则记失败原因；排队中也可直接收尾（取消/未开始就失败）。
func (r *Registry) Finish(id int64, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.find(id)
	if rec == nil || (rec.Status != Running && rec.Status != Queued) {
		return
	}
	rec.Finished = r.now()
	if err != nil {
		if errors.Is(err, context.Canceled) {
			rec.Status = Cancelled
			return
		}
		rec.Status = Failed
		rec.Err = err.Error()
		return
	}
	rec.Status = Done
	if rec.Size > 0 {
		rec.Done = rec.Size
	}
	// 完成显示平均速度：总字节 / 耗时。
	if el := rec.Finished.Sub(rec.Started).Seconds(); el > 0 {
		rec.Speed = float64(rec.Done) / el
	}
}

// List 全部记录的副本，最新在前。
func (r *Registry) List() []Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Record, len(r.records))
	for i, rec := range r.records {
		out[i] = *rec
	}
	return out
}

// FinishedCount 已完成/失败/已取消的条数（清空按钮可用态）；排队和进行中的不算。
func (r *Registry) FinishedCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, rec := range r.records {
		if rec.Status == Done || rec.Status == Failed || rec.Status == Cancelled {
			n++
		}
	}
	return n
}

// ClearFinished 只清已完成、失败和已取消的，排队与进行中的保留；返回清掉的记录供撤销。
func (r *Registry) ClearFinished() []Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	kept := r.records[:0]
	var removed []Record
	for _, rec := range r.records {
		if rec.Status == Running || rec.Status == Queued {
			kept = append(kept, rec)
		} else {
			removed = append(removed, *rec)
		}
	}
	r.records = kept
	return removed
}

// Restore 把 ClearFinished 清掉的记录放回（撤销）：已存在或入参内
// 重复的 ID 不重复加，按 ID 倒序保持最新在前，总数仍封顶 200
// （先淘汰最旧已结束，排队/进行中不淘汰）。
func (r *Registry) Restore(records []Record) {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := map[int64]bool{}
	for _, rec := range r.records {
		seen[rec.ID] = true
		if rec.ID > r.seq {
			r.seq = rec.ID
		}
	}
	for i := range records {
		if records[i].ID > r.seq {
			r.seq = records[i].ID
		}
		if !seen[records[i].ID] {
			seen[records[i].ID] = true
			rec := records[i]
			r.records = append(r.records, &rec)
		}
	}
	slices.SortStableFunc(r.records, func(a, b *Record) int {
		switch {
		case a.ID > b.ID:
			return -1
		case a.ID < b.ID:
			return 1
		}
		return 0
	})
	for len(r.records) > 200 {
		idx := -1
		for i := len(r.records) - 1; i >= 0; i-- {
			if st := r.records[i].Status; st == Done || st == Failed || st == Cancelled {
				idx = i
				break
			}
		}
		if idx < 0 {
			break
		}
		r.records = append(r.records[:idx], r.records[idx+1:]...)
	}
}

// SetNote 给记录加附带说明（从头传等提示），界面悬停显示。
func (r *Registry) SetNote(id int64, note string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rec := r.find(id); rec != nil && (rec.Status == Running || rec.Status == Queued) {
		rec.Note = note // 已结束的记录不被迟到提示改写
	}
}
