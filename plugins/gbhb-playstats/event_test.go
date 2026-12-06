package main

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

// eventJSON 构造一条宿主播放事件（字段名与教程第 6 节一致）。
func eventJSON(t *testing.T, name, user, item, itemType string, pos, runtime int64, paused, completed bool) sdk.Event {
	t.Helper()
	payload := map[string]any{
		"Session": map[string]any{
			"UserID": user, "UserName": user, "DeviceName": "Apple TV", "Client": "Infuse",
			"ItemID": item, "PlaySessionID": "sess-1", "PositionTicks": pos, "RuntimeTicks": runtime,
			"IsPaused": paused, "Bitrate": 8000000, "Container": "mkv",
		},
		"ItemType":           itemType,
		"ItemName":           "测试条目",
		"PlayedToCompletion": completed,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return sdk.Event{Name: name, Data: b}
}

func newTestApp(t *testing.T) *app {
	t.Helper()
	st, err := OpenStore(filepath.Join(t.TempDir(), "sessions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	a := &app{store: st, loc: time.UTC, live: map[string]*active{}}
	cfg := settings{retentionDays: 365, maxRecords: 1000, completionPercent: 90, useProgress: true, minWatchSeconds: 0}
	a.cfg.Store(&cfg)
	return a
}

func TestEventFlowSavesSession(t *testing.T) {
	a := newTestApp(t)
	runtime := int64(600 * ticksPerSecond)
	a.onEvent(nil, eventJSON(t, "playback.started", "u1", "i1", "Movie", 0, runtime, false, false))
	if a.activeCount() != 1 {
		t.Fatalf("开始播放后应有 1 个活动会话，实际 %d", a.activeCount())
	}
	a.onEvent(nil, eventJSON(t, "playback.progress", "u1", "i1", "Movie", 30*ticksPerSecond, runtime, false, false))
	a.onEvent(nil, eventJSON(t, "playback.paused", "u1", "i1", "Movie", 40*ticksPerSecond, runtime, true, false))
	a.onEvent(nil, eventJSON(t, "playback.stopped", "u1", "i1", "Movie", runtime, runtime, false, true))

	if a.activeCount() != 0 {
		t.Fatalf("停止后不应有活动会话，实际 %d", a.activeCount())
	}
	all, _ := a.store.Snapshot()
	if len(all) != 1 {
		t.Fatalf("应保存 1 条记录，实际 %d", len(all))
	}
	s := all[0]
	if s.UserName != "u1" || s.ItemName != "测试条目" || s.Client != "Infuse" || s.DeviceName != "Apple TV" {
		t.Fatalf("事件字段没有正确解析：%+v", s)
	}
	if !s.Completed {
		t.Fatal("宿主标记看完时应记为看完")
	}
	if s.WatchedTicks <= 0 {
		t.Fatalf("应累计观看时长，实际 %d", s.WatchedTicks)
	}
	if s.RuntimeTicks != runtime || s.Container != "mkv" || s.Bitrate != 8000000 {
		t.Fatalf("时长 / 容器 / 码率不对：%+v", s)
	}
}

func TestProgressWithoutStartIsIgnored(t *testing.T) {
	a := newTestApp(t)
	a.onEvent(nil, eventJSON(t, "playback.progress", "u1", "i1", "Movie", 10*ticksPerSecond, 0, false, false))
	if a.activeCount() != 0 || a.store.Len() != 0 {
		t.Fatal("没有开始事件的进度不应新建记录")
	}
}

func TestOtherTypeSkippedUnlessEnabled(t *testing.T) {
	a := newTestApp(t)
	a.onEvent(nil, eventJSON(t, "playback.started", "u1", "i1", "MusicVideo", 0, 0, false, false))
	if a.activeCount() != 0 {
		t.Fatal("默认不记录电影和剧集之外的类型")
	}
	cfg := *a.cfg.Load()
	cfg.recordOther = true
	a.cfg.Store(&cfg)
	a.onEvent(nil, eventJSON(t, "playback.started", "u1", "i1", "MusicVideo", 0, 0, false, false))
	if a.activeCount() != 1 {
		t.Fatal("开启「记录其他类型」后应记录")
	}
}

func TestShortSessionNotSaved(t *testing.T) {
	a := newTestApp(t)
	cfg := *a.cfg.Load()
	cfg.minWatchSeconds = 3600
	a.cfg.Store(&cfg)
	a.onEvent(nil, eventJSON(t, "playback.started", "u1", "i1", "Movie", 0, 0, false, false))
	a.onEvent(nil, eventJSON(t, "playback.stopped", "u1", "i1", "Movie", 10*ticksPerSecond, 0, false, false))
	if a.store.Len() != 0 {
		t.Fatal("低于最短时长的会话不应保存")
	}
}

func TestUnknownEventIgnored(t *testing.T) {
	a := newTestApp(t)
	a.onEvent(nil, sdk.Event{Name: "auth.login_succeeded", Data: []byte(`{}`)})
	if a.activeCount() != 0 || a.store.Len() != 0 {
		t.Fatal("未订阅的事件不应处理")
	}
}
