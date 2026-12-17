package measgen

import (
	"sync"
	"testing"
	"time"
)

type res struct {
	Wave []float64
	Tag  string
}

// 核心回归：某一轮失败时，绝不能拿到上一轮的旧数据。
func TestFailedRoundReturnsNothing(t *testing.T) {
	h := New[res]()

	// 第一轮：成功
	g1 := h.Begin()
	h.Publish(g1, res{Tag: "round1", Wave: []float64{1, 2, 3}}, true)
	if v, ok := h.Get(g1); !ok || v.Tag != "round1" {
		t.Fatalf("第一轮结果应为 round1，得到 ok=%v tag=%q", ok, v.Tag)
	}

	// 第二轮：失败（比如探头没就绪、取数为空）
	g2 := h.Begin()
	h.Publish(g2, res{}, false)

	if _, ok := h.Get(g2); ok {
		t.Fatal("第二轮失败却取到了数据 —— 这正是本次要修的 bug")
	}
	// 关键：不存在任何"退回上一轮"的路径
	if _, ok := h.Latest(); ok {
		t.Fatal("最近一轮失败时，Latest 不应回退到更早的成功数据")
	}
	if _, ok := h.Get(999); ok {
		t.Fatal("不存在的代号不应取到结果")
	}
}

// 远程请求的关键路径：拿自己的代号取结果，失败就报错
func TestRequestPathBehaviour(t *testing.T) {
	h := New[res]()
	// 第一次请求成功
	g := h.Begin()
	go func() { h.Publish(g, res{Tag: "ok", Wave: []float64{5}}, true) }()
	if !h.Wait(g, time.Second) {
		t.Fatal("未等到测量完成")
	}
	if v, ok := h.Get(g); !ok || v.Tag != "ok" {
		t.Fatal("第一次请求应拿到自己的数据")
	}

	// 第二次请求失败：必须报错，不能写 CSV
	g2 := h.Begin()
	go func() { h.Publish(g2, res{}, false) }()
	if !h.Wait(g2, time.Second) {
		t.Fatal("未等到测量完成")
	}
	if v, ok := h.Get(g2); ok {
		t.Fatalf("第二次失败却拿到数据 %+v —— 会写出上一次测试的 CSV", v)
	}
}

// 串行多轮：每轮各取各的，不串数据
func TestSequentialRoundsAreIsolated(t *testing.T) {
	h := New[res]()
	for i := 0; i < 20; i++ {
		gen := h.Begin()
		h.Publish(gen, res{Wave: []float64{float64(i), float64(i * 2)}}, true)
		v, ok := h.Get(gen)
		if !ok {
			t.Fatalf("第 %d 轮取不到自己的结果", i)
		}
		if len(v.Wave) != 2 || v.Wave[0] != float64(i) {
			t.Fatalf("第 %d 轮数据串了：%v", i, v.Wave)
		}
	}
}

// 并发多轮同时发布，各取各的（轮数不超过保留窗口）
func TestConcurrentRoundsAreIsolated(t *testing.T) {
	h := New[res]()
	const n = 10 // 必须 <= keepResults
	gens := make([]int64, n)
	for i := 0; i < n; i++ {
		gens[i] = h.Begin()
	}
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			h.Publish(gens[i], res{Wave: []float64{float64(i)}}, true)
		}(i)
	}
	wg.Wait()

	for i := 0; i < n; i++ {
		v, ok := h.Get(gens[i])
		if !ok {
			t.Fatalf("第 %d 轮取不到自己的结果", i)
		}
		if len(v.Wave) != 1 || v.Wave[0] != float64(i) {
			t.Fatalf("第 %d 轮数据串了：%v", i, v.Wave)
		}
	}
}

// 不等就取，必须是失败而不是零值成功
func TestGetBeforePublishFails(t *testing.T) {
	h := New[res]()
	g := h.Begin()
	if _, ok := h.Get(g); ok {
		t.Fatal("尚未发布就取到了结果")
	}
	if h.Wait(g, 50*time.Millisecond) {
		t.Fatal("未发布结果却 Wait 成功返回")
	}
}

// 老轮次被淘汰后，Get 必须返回失败而不是零值成功
func TestEvictionDoesNotReturnZeroAsSuccess(t *testing.T) {
	h := New[res]()
	first := h.Begin()
	h.Publish(first, res{Wave: []float64{1}}, true)
	for i := 0; i < keepResults+5; i++ {
		g := h.Begin()
		h.Publish(g, res{Wave: []float64{float64(i)}}, true)
	}
	if _, ok := h.Get(first); ok {
		t.Fatal("已被淘汰的老代号不应还能取到结果")
	}
}
