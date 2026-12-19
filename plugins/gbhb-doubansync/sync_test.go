package main

import (
	"path/filepath"
	"testing"
)

type testDir string

func (d testDir) DataDir() string { return string(d) }

func newTestApp() *app {
	return &app{st: newState(), mp: map[string]*mapping{}, seasonCache: map[string][]item{}}
}

func TestMarkUnchanged(t *testing.T) {
	a := newTestApp()
	in := interest{Status: "wish", CreateTime: "2026-01-01 10:00:00", Subject: subject{ID: "1"}}
	if a.markUnchanged("1", in) {
		t.Error("没有记录时应为 false")
	}
	a.st.Marks["1"] = &markRec{Status: "wish", CreateTime: in.CreateTime, ItemID: "100", AppliedAt: 1}
	if !a.markUnchanged("1", in) {
		t.Error("同状态同时间已应用应为 true")
	}
	in2 := interest{Status: "done", CreateTime: "2026-02-01 10:00:00", Subject: subject{ID: "1"}}
	if a.markUnchanged("1", in2) {
		t.Error("状态变化应为 false")
	}
	a.st.Marks["1"].ItemID = ""
	if a.markUnchanged("1", in) {
		t.Error("未匹配应为 false（下次重试匹配）")
	}
	a.st.Marks["1"].ItemID = "100"
	a.st.Ignored["1"] = true
	if !a.markUnchanged("1", in2) {
		t.Error("已忽略应为 true")
	}
}

func TestCounts(t *testing.T) {
	a := newTestApp()
	a.st.Marks["1"] = &markRec{Status: "wish", ItemID: "100"}
	a.st.Marks["2"] = &markRec{Status: "done", ItemID: "200"}
	a.st.Marks["3"] = &markRec{Status: "wish", ItemID: ""}
	a.st.Marks["4"] = &markRec{Status: "done", ItemID: ""}
	a.st.Ignored["4"] = true
	wish, done, unmatched := a.counts()
	if wish != 2 || done != 1 || unmatched != 1 {
		t.Errorf("counts = %d/%d/%d, want 2/1/1", wish, done, unmatched)
	}
}

func TestStateRoundtrip(t *testing.T) {
	dir := testDir(t.TempDir())
	a := newTestApp()
	a.st.UID = "123"
	a.st.Marks["1"] = &markRec{Status: "done", ItemID: "100", Title: "片", AppliedAt: 5}
	a.mp["1"] = &mapping{Imdb: "tt0111161", ItemID: "100", At: 5}
	a.addLog("info", "测试")
	if err := a.persist(dir); err != nil {
		t.Fatal(err)
	}
	b := newTestApp()
	if err := b.load(filepath.Join(string(dir))); err != nil {
		t.Fatal(err)
	}
	if b.st.UID != "123" || b.st.Marks["1"].ItemID != "100" || b.mp["1"].Imdb != "tt0111161" || len(b.st.Log) != 1 {
		t.Errorf("roundtrip 不一致: %+v %+v", b.st, b.mp)
	}
}

func TestLogCap(t *testing.T) {
	a := newTestApp()
	for i := 0; i < 100; i++ {
		a.addLog("info", "x")
	}
	if len(a.st.Log) != 60 {
		t.Errorf("log 长度 = %d, want 60", len(a.st.Log))
	}
}
