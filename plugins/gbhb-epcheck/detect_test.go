package main

import (
	"reflect"
	"testing"
)

func ep(season, num int) item {
	s, n := season, num
	return item{ID: "e", ParentIndexNumber: &s, IndexNumber: &n}
}

// epsRange 造出某一季从 from 到 to 的全部单集。
func epsRange(season, from, to int) []item {
	out := make([]item, 0, to-from+1)
	for n := from; n <= to; n++ {
		out = append(out, ep(season, n))
	}
	return out
}

func TestBuildSeasonReportDetectsGaps(t *testing.T) {
	r := buildSeasonReport(1, []item{ep(1, 1), ep(1, 2), ep(1, 4)})
	if !reflect.DeepEqual(r.Missing, []int{3}) {
		t.Fatalf("应报缺 E03，实际 %v", r.Missing)
	}
	if r.Min != 1 || r.Max != 4 || r.Count != 3 {
		t.Fatalf("范围或数量不对：%+v", r)
	}
	if !r.HasIssue() {
		t.Fatal("有断档时应算有问题")
	}
}

func TestBuildSeasonReportClean(t *testing.T) {
	r := buildSeasonReport(1, []item{ep(1, 1), ep(1, 2), ep(1, 3)})
	if r.HasIssue() {
		t.Fatalf("连续集号不应有问题：%+v", r)
	}
	if !reflect.DeepEqual(r.Present, []int{1, 2, 3}) {
		t.Fatalf("存在的集号不对：%v", r.Present)
	}
	if r.Missing == nil || r.Duplicates == nil {
		t.Fatal("空切片应序列化为 [] 而不是 null")
	}
}

func TestBuildSeasonReportDuplicatesAndNoNumber(t *testing.T) {
	s := 1
	noNum := item{ID: "x", ParentIndexNumber: &s}
	r := buildSeasonReport(1, []item{ep(1, 5), ep(1, 5), noNum})
	if !reflect.DeepEqual(r.Duplicates, []int{5}) {
		t.Fatalf("应报重复 E05，实际 %v", r.Duplicates)
	}
	if r.NoNumber != 1 {
		t.Fatalf("应记 1 条无集号，实际 %d", r.NoNumber)
	}
	if len(r.Missing) != 0 {
		t.Fatalf("季级不处理起始缺口，应为空，实际 %v", r.Missing)
	}
}

func TestApplyStartGapsSmallGapCountsAsMissing(t *testing.T) {
	// 第 2 季从 E02 开始（上一季到 E10）：重新编号，缺 E01
	seasons := []seasonReport{buildSeasonReport(1, epsRange(1, 1, 10)), buildSeasonReport(2, []item{ep(2, 2), ep(2, 3)})}
	if absolute := applyStartGaps(seasons); absolute {
		t.Fatal("不应判为绝对集号")
	}
	if !reflect.DeepEqual(seasons[1].Missing, []int{1}) {
		t.Fatalf("应报缺 E01，实际 %v", seasons[1].Missing)
	}
}

func TestApplyStartGapsLargeGapIsPending(t *testing.T) {
	// 第 2 季从 E50 开始（上一季到 E10）：差太多，只标待确认
	seasons := []seasonReport{buildSeasonReport(1, epsRange(1, 1, 10)), buildSeasonReport(2, []item{ep(2, 50), ep(2, 51)})}
	if absolute := applyStartGaps(seasons); !absolute {
		t.Fatal("集号往上走应判为绝对集号")
	}
	if len(seasons[1].Missing) != 0 {
		t.Fatalf("不应算缺集，实际 %v", seasons[1].Missing)
	}
	if seasons[1].PendingGap != 39 {
		t.Fatalf("应记季间待确认 39 集，实际 %d", seasons[1].PendingGap)
	}
}

func TestApplyStartGapsAbsoluteNumbering(t *testing.T) {
	// 航海王式：第 1 季 1–61，第 2 季 62–70，第 3 季 73–80（小缺口算缺集），第 4 季 100–110（大缺口待确认）
	seasons := []seasonReport{
		buildSeasonReport(1, epsRange(1, 1, 61)),
		buildSeasonReport(2, epsRange(2, 62, 70)),
		buildSeasonReport(3, epsRange(3, 73, 80)),
		buildSeasonReport(4, epsRange(4, 100, 110)),
	}
	if absolute := applyStartGaps(seasons); !absolute {
		t.Fatal("应判为绝对集号")
	}
	if len(seasons[1].Missing) != 0 {
		t.Fatalf("第 2 季不应有缺集，实际 %v", seasons[1].Missing)
	}
	if !reflect.DeepEqual(seasons[2].Missing, []int{71, 72}) {
		t.Fatalf("第 3 季应报边界缺口 71–72，实际 %v", seasons[2].Missing)
	}
	if seasons[3].PendingGap != 19 || len(seasons[3].Missing) != 0 {
		t.Fatalf("第 4 季大缺口应只记待确认 19 集：%+v", seasons[3])
	}
}

func TestApplyStartGapsFirstSeason(t *testing.T) {
	// 库里只有第 18 季（749–803）：首季没有上一季可比，只标待确认
	seasons := []seasonReport{buildSeasonReport(18, epsRange(18, 749, 803))}
	if absolute := applyStartGaps(seasons); absolute {
		t.Fatal("没有上一季时不应判为绝对集号")
	}
	if len(seasons[0].Missing) != 0 || seasons[0].StartOffset != 748 {
		t.Fatalf("应只标待确认 748 集：%+v", seasons[0])
	}
}

func TestBuildSeriesReportGroupsBySeason(t *testing.T) {
	series := item{ID: "s1", Name: "某剧", ProviderIDs: map[string]string{"Tmdb": "123"}, Path: "/strm/x"}
	eps := []item{ep(1, 1), ep(1, 2), ep(2, 1), ep(2, 3), ep(0, 1)}
	sr := buildSeriesReport(series, eps, "国产剧集", true)
	if sr.TmdbID != "123" || sr.Library != "国产剧集" || sr.EpisodeCount != 5 {
		t.Fatalf("剧信息不对：%+v", sr)
	}
	if len(sr.Seasons) != 2 { // 第 0 季被忽略
		t.Fatalf("应只有 2 季，实际 %d", len(sr.Seasons))
	}
	if sr.Seasons[0].Season != 1 || sr.Seasons[1].Season != 2 {
		t.Fatalf("季应按季号升序：%+v", sr.Seasons)
	}
	if sr.IssueCount != 1 { // 只有第 2 季缺 E02
		t.Fatalf("应有 1 个有问题的季，实际 %d", sr.IssueCount)
	}
	sr2 := buildSeriesReport(series, eps, "国产剧集", false)
	if len(sr2.Seasons) != 3 {
		t.Fatalf("不忽略特别篇时应为 3 季，实际 %d", len(sr2.Seasons))
	}
}

func TestBuildSeriesReportUnknownSeason(t *testing.T) {
	series := item{ID: "s1", Name: "综艺"}
	sr := buildSeriesReport(series, []item{{ID: "e1"}}, "综艺", true)
	if len(sr.Seasons) != 1 || sr.Seasons[0].Season != -1 {
		t.Fatalf("没有季号的条目应归到 -1：%+v", sr.Seasons)
	}
	if sr.Seasons[0].NoNumber != 1 {
		t.Fatalf("应记 1 条无集号，实际 %d", sr.Seasons[0].NoNumber)
	}
}

func TestSummarize(t *testing.T) {
	rep := &report{Series: []seriesReport{
		buildSeriesReport(item{ID: "a", Name: "A"}, []item{ep(1, 1), ep(1, 3)}, "库1", true),
		buildSeriesReport(item{ID: "b", Name: "B"}, []item{ep(1, 1), ep(1, 2)}, "库1", true),
	}}
	rep.Orphans = []orphanGroup{{Library: "库1", Count: 3}}
	summarize(rep)
	if rep.SeriesCount != 2 || rep.EpisodeCount != 4 {
		t.Fatalf("剧数 / 集数不对：%+v", rep)
	}
	if rep.IssueSeries != 1 || rep.IssueSeasons != 1 || rep.MissingEpisodes != 1 {
		t.Fatalf("问题计数不对：%+v", rep)
	}
	if rep.OrphanEpisodes != 3 {
		t.Fatalf("孤儿集计数不对：%d", rep.OrphanEpisodes)
	}
}
