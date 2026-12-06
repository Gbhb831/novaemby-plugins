package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStoreAppendReloadDedupe(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sessions.jsonl")
	st, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Len() != 0 {
		t.Fatalf("空文件应有 0 条记录，实际 %d", st.Len())
	}
	s := &Session{ID: "a", UserID: "u1", UserName: "甲", ItemID: "i1", ItemName: "片", ItemType: "Movie", StartedAt: 100, WatchedTicks: 60 * ticksPerSecond}
	if err := st.Append(s); err != nil {
		t.Fatal(err)
	}
	if err := st.Append(&Session{ID: "a", StartedAt: 200}); err != nil { // 重复 ID 忽略
		t.Fatal(err)
	}
	if st.Len() != 1 {
		t.Fatalf("重复 ID 应被忽略，实际 %d 条", st.Len())
	}
	st2, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if st2.Len() != 1 {
		t.Fatalf("重新打开应有 1 条记录，实际 %d", st2.Len())
	}
	if got := st2.sessions[0].WatchedSeconds(); got != 60 {
		t.Fatalf("观看时长应为 60 秒，实际 %d", got)
	}
}

func TestStoreSkipsCorruptLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sessions.jsonl")
	content := "{\"id\":\"ok\",\"startedAt\":1}\n这不是 JSON\n{\"id\":\"ok2\",\"startedAt\":2}"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Len() != 2 {
		t.Fatalf("应有 2 条有效记录，实际 %d", st.Len())
	}
	if st.BadLines() != 1 {
		t.Fatalf("应跳过 1 行损坏内容，实际 %d", st.BadLines())
	}
}

func TestStoreReplaceRewritesFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sessions.jsonl")
	st, _ := OpenStore(path)
	for _, id := range []string{"a", "b", "c"} {
		if err := st.Append(&Session{ID: id, StartedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Replace([]*Session{{ID: "b", StartedAt: 1}}); err != nil {
		t.Fatal(err)
	}
	if st.Len() != 1 {
		t.Fatalf("替换后应有 1 条，实际 %d", st.Len())
	}
	st2, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if st2.Len() != 1 || st2.sessions[0].ID != "b" {
		t.Fatalf("磁盘内容应为仅 b，实际 %d 条", st2.Len())
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("临时文件应已删除")
	}
}

func TestAdvanceCountsForwardProgressOnly(t *testing.T) {
	t0 := time.Unix(1000, 0)
	ac := &active{s: &Session{}, lastPos: 0, lastAt: t0}
	// 正常播放 10 秒
	ac.advance(10*ticksPerSecond, t0.Add(10*time.Second), true)
	if got := ac.s.WatchedSeconds(); got != 10 {
		t.Fatalf("应累计 10 秒，实际 %d", got)
	}
	// 拖回开头：不计入
	ac.advance(0, t0.Add(11*time.Second), true)
	if got := ac.s.WatchedSeconds(); got != 10 {
		t.Fatalf("拖回不应计入，实际 %d", got)
	}
	// 向前拖动 1 小时，但真实时间只过了 5 秒：按真实时间封顶
	ac.advance(3600*ticksPerSecond, t0.Add(16*time.Second), true)
	if got := ac.s.WatchedSeconds(); got > 10+8 {
		t.Fatalf("拖动不应虚增时长，实际 %d 秒", got)
	}
}

func TestAdvanceWallClockModeAndPause(t *testing.T) {
	t0 := time.Unix(2000, 0)
	ac := &active{s: &Session{}, lastAt: t0}
	ac.advance(0, t0.Add(30*time.Second), false) // 不按进度：按经过时间
	if got := ac.s.WatchedSeconds(); got != 30 {
		t.Fatalf("应累计 30 秒，实际 %d", got)
	}
	ac.paused = true
	ac.advance(0, t0.Add(90*time.Second), false) // 暂停期间不计入
	if got := ac.s.WatchedSeconds(); got != 30 {
		t.Fatalf("暂停不应计入，实际 %d", got)
	}
	ac.paused = false
	ac.advance(0, t0.Add(100*time.Second), false)
	if got := ac.s.WatchedSeconds(); got != 40 {
		t.Fatalf("恢复后应再计 10 秒，实际 %d", got)
	}
}
