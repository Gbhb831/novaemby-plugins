package main

import (
	"testing"
	"time"
)

func mk(id, user, item, series string, started int64, watchedSec int64, completed bool) *Session {
	return &Session{ID: id, UserID: user, UserName: user, ItemID: item, ItemName: item, ItemType: "Episode",
		SeriesID: series, SeriesName: series, StartedAt: started, WatchedTicks: watchedSec * ticksPerSecond, Completed: completed}
}

func sample() []*Session {
	return []*Session{
		mk("1", "u1", "e1", "s1", 1_700_000_000, 600, true),
		mk("2", "u1", "e2", "s1", 1_700_003_600, 300, false),
		mk("3", "u2", "m1", "", 1_700_007_200, 1200, true),
	}
}

func TestFilterSince(t *testing.T) {
	now := time.Unix(1_700_100_000, 0)
	all := []*Session{
		mk("recent", "u1", "e1", "s1", now.Unix()-3600, 600, true),
		mk("old", "u1", "e2", "s1", now.Unix()-2*86400, 300, false),
	}
	if got := len(filterSince(all, 1, now)); got != 1 {
		t.Fatalf("最近 1 天应只剩 1 条，实际 %d", got)
	}
	if got := len(filterSince(all, 7, now)); got != 2 {
		t.Fatalf("最近 7 天应包含 2 条，实际 %d", got)
	}
	if got := len(filterSince(all, 0, now)); got != 2 {
		t.Fatalf("days=0 应返回全部，实际 %d", got)
	}
}

func TestBuildSummary(t *testing.T) {
	now := time.Unix(1_700_010_000, 0)
	s := buildSummary(sample(), 30, 2, 3, time.UTC, now)
	if s.Sessions != 3 || s.Users != 2 || s.Items != 2 {
		t.Fatalf("会话/用户/内容数不对：%+v", s)
	}
	if s.WatchedSeconds != 2100 {
		t.Fatalf("总时长应为 2100 秒，实际 %d", s.WatchedSeconds)
	}
	if s.Completed != 2 || s.CompletionRate < 66 || s.CompletionRate > 67 {
		t.Fatalf("看完率不对：%+v", s)
	}
	if s.ActiveNow != 2 || s.TotalRecords != 3 {
		t.Fatalf("活动会话/总记录数不对：%+v", s)
	}
}

func TestByUserAndDevice(t *testing.T) {
	users := byUser(sample())
	if len(users) != 2 || users[0].UserID != "u2" { // u2 看得更久，排前面
		t.Fatalf("用户排序不对：%+v", users)
	}
	if users[1].Items != 1 { // u1 的两集属于同一部剧
		t.Fatalf("u1 的内容数应为 1，实际 %d", users[1].Items)
	}
	devices := byDevice(sample())
	if len(devices) != 1 || devices[0].Users != 2 {
		t.Fatalf("设备聚合不对：%+v", devices)
	}
}

func TestByItemGroupsSeries(t *testing.T) {
	items := byItem(sample(), 0)
	if len(items) != 2 {
		t.Fatalf("剧集应按剧名归并，实际 %d 项", len(items))
	}
	if items[0].Key != "series:s1" && items[1].Key != "series:s1" {
		t.Fatalf("缺少剧集归并项：%+v", items)
	}
	if top := byItem(sample(), 1); len(top) != 1 {
		t.Fatalf("limit=1 应只返回 1 项，实际 %d", len(top))
	}
}

func TestByDayFillsRange(t *testing.T) {
	now := time.Unix(1_700_010_000, 0)
	days := byDay(sample(), 7, time.UTC, now)
	if len(days) != 7 {
		t.Fatalf("应补齐 7 天，实际 %d", len(days))
	}
	total := int64(0)
	for _, d := range days {
		total += d.WatchedSeconds
	}
	if total != 2100 {
		t.Fatalf("按天合计应为 2100 秒，实际 %d", total)
	}
	if days[6].Date != now.UTC().Format("2006-01-02") {
		t.Fatalf("最后一天应为今天，实际 %s", days[6].Date)
	}
}

func TestHeatmap(t *testing.T) {
	hm := heatmap(sample(), time.UTC)
	if len(hm.Seconds) != 7 || len(hm.Seconds[0]) != 24 {
		t.Fatal("热力图应为 7×24")
	}
	var total int64
	for _, row := range hm.Seconds {
		for _, v := range row {
			total += v
		}
	}
	if total != 2100 {
		t.Fatalf("热力图合计应为 2100 秒，实际 %d", total)
	}
	if hm.Max <= 0 {
		t.Fatal("最大值应大于 0")
	}
}

func TestTitle(t *testing.T) {
	season, episode := 1, 2
	s := &Session{ItemName: "第二集", SeriesName: "某剧", SeasonNumber: &season, EpisodeNumber: &episode}
	if got := s.Title(); got != "某剧 S01E02 第二集" {
		t.Fatalf("标题不对：%s", got)
	}
	if got := (&Session{ItemName: "电影"}).Title(); got != "电影" {
		t.Fatalf("电影标题不对：%s", got)
	}
}
