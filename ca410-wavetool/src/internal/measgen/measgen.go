// Package measgen 管理"测量代号 → 结果"的登记、发布与取值。
//
// 背景 bug：测量结果曾长期放在一个全局变量里（"最后一次波形"）。
// 某一轮测量失败时，全局变量仍保留上一轮的数据，调用方照旧把它写进
// 新文件名 —— 于是"新文件里装的是上一次测试的数据"。
//
// 这里的约定：
//   - 每轮测量先 Begin() 拿一个唯一代号；
//   - 该轮结束时必须 Publish(gen, 结果, 是否成功)；
//   - 取值 Get(gen) 只会拿到「这个代号自己那一轮」的结果，
//     那一轮失败、代号不存在或已被淘汰，一律返回失败。
//
// 关键点：结果按代号索引，不存在"取不到就退回最近一次"的路径。
// 因此无论前一轮成功与否，都不可能把别人的数据当成自己的。
package measgen

import (
	"sync"
	"time"
)

// keepResults 保留最近多少轮的结果，防止无限增长。
// 正常使用是串行的，留几轮是为了让稍晚来取的调用方仍能命中。
const keepResults = 16

// Hub 是代号分配与结果发布的中枢，并发安全。
type Hub[T any] struct {
	mu      sync.Mutex
	seq     int64
	doneGen int64
	waiters map[int64]chan struct{}
	order   []int64

	resMu sync.RWMutex
	byGen map[int64]T
	okGen map[int64]bool
	last  int64 // 最近一次发布的代号
}

// New 创建 Hub
func New[T any]() *Hub[T] {
	return &Hub[T]{
		waiters: make(map[int64]chan struct{}),
		byGen:   make(map[int64]T),
		okGen:   make(map[int64]bool),
	}
}

// Begin 分配一个新代号，并登记等待通道
func (h *Hub[T]) Begin() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seq++
	gen := h.seq
	h.waiters[gen] = make(chan struct{})
	return gen
}

// Wait 阻塞等待某一代号结束，返回是否在超时前等到
func (h *Hub[T]) Wait(gen int64, d time.Duration) bool {
	h.mu.Lock()
	ch := h.waiters[gen]
	h.mu.Unlock()
	if ch == nil {
		// 已发布（通道已回收）：该代号有记录就算等到
		h.resMu.RLock()
		_, has := h.byGen[gen]
		h.resMu.RUnlock()
		return has
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ch:
		return true
	case <-t.C:
		return false
	}
}

// Publish 发布某一代号的测量结果并唤醒等待者。
// ok=false 表示这一轮失败，其后 Get 对该代号一律返回失败。
func (h *Hub[T]) Publish(gen int64, v T, ok bool) {
	h.resMu.Lock()
	h.byGen[gen] = v
	h.okGen[gen] = ok
	h.last = gen
	h.resMu.Unlock()

	h.mu.Lock()
	if gen > h.doneGen {
		h.doneGen = gen
	}
	h.order = append(h.order, gen)
	var evicted []int64
	if len(h.order) > keepResults {
		n := len(h.order) - keepResults
		evicted = append(evicted, h.order[:n]...)
		h.order = append([]int64{}, h.order[n:]...)
	}
	ch := h.waiters[gen]
	if ch != nil {
		close(ch)
		delete(h.waiters, gen)
	}
	h.mu.Unlock()

	if len(evicted) > 0 {
		h.resMu.Lock()
		for _, g := range evicted {
			delete(h.byGen, g)
			delete(h.okGen, g)
		}
		h.resMu.Unlock()
	}
}

// Get 取某一代号本身的结果。只有该轮成功才返回 true。
// 注意：绝不会返回"另一轮"的数据。
func (h *Hub[T]) Get(gen int64) (T, bool) {
	h.resMu.RLock()
	v, has := h.byGen[gen]
	ok := h.okGen[gen]
	h.resMu.RUnlock()
	if !has || !ok {
		var zero T
		return zero, false
	}
	return v, true
}

// Latest 取最近一次发布的那一轮结果（供 READ 这类只读导出使用）。
// 最近一轮失败时返回 false，绝不回退到更早的成功结果。
func (h *Hub[T]) Latest() (T, bool) {
	h.resMu.RLock()
	g, has := h.last, false
	if h.last != 0 {
		_, has = h.byGen[g]
	}
	var v T
	var ok bool
	if has {
		v = h.byGen[g]
		ok = h.okGen[g]
	}
	h.resMu.RUnlock()
	if !has || !ok {
		var zero T
		return zero, false
	}
	return v, true
}

// LastGen 返回最近一次发布结果的代号（0 表示还没发布过）
func (h *Hub[T]) LastGen() int64 {
	h.resMu.RLock()
	g := h.last
	h.resMu.RUnlock()
	return g
}
