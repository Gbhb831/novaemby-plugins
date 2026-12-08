// 缺集判定与报告模型。
package main

import (
	"sort"
)

// startGapLimit 首季（或重新从 1 编号的季）起始集号只大出这么多时，才当作真的缺了前几集；
// 超过这个数更可能是绝对集号（例如航海王 S18 从 E749 开始），只标「待确认」，不算缺集。
const startGapLimit = 3

// seasonReport 一季的检查结果。
type seasonReport struct {
	Season      int   `json:"season"`      // 季号；-1 表示宿主没有给季号
	Count       int   `json:"count"`       // 库内条目数
	Present     []int `json:"present"`     // 库内存在的集号（升序、去重）
	Missing     []int `json:"missing"`     // 确认缺失的集号（季内空洞 + 季间边界缺口 + 起始缺口）
	Duplicates  []int `json:"duplicates"`  // 重复出现的集号
	NoNumber    int   `json:"noNumber"`    // 没有集号的条目数
	Min         int   `json:"min"`         // 最小集号（0 = 没有）
	Max         int   `json:"max"`         // 最大集号（0 = 没有）
	StartOffset int   `json:"startOffset"` // 起始集号之前的集数；大于 0 表示待确认（可能是绝对集号）
	PendingGap  int   `json:"pendingGap"`  // 与上一季之间的集号缺口过大，待确认（可能是整季缺失或编号不连续）
}

// HasIssue 这一季是否有问题或待确认项。
func (s seasonReport) HasIssue() bool {
	return len(s.Missing) > 0 || len(s.Duplicates) > 0 || s.NoNumber > 0 || s.StartOffset > 0 || s.PendingGap > 0
}

// seriesReport 一部剧的检查结果。
type seriesReport struct {
	SeriesID          string         `json:"seriesId"`
	Name              string         `json:"name"`
	TmdbID            string         `json:"tmdbId"`
	Library           string         `json:"library"`
	Year              int            `json:"year"`
	Path              string         `json:"path"`
	EpisodeCount      int            `json:"episodeCount"`
	IssueCount        int            `json:"issueCount"`        // 有问题或待确认的季数
	AbsoluteNumbering bool           `json:"absoluteNumbering"` // 各季集号连续递增（绝对集号）
	Seasons           []seasonReport `json:"seasons"`
}

// orphanGroup 找不到所属剧集的单集（SeriesId 在本库剧集列表里没有）。
type orphanGroup struct {
	Library     string `json:"library"`
	SeriesID    string `json:"seriesId"`
	SeriesName  string `json:"seriesName"`
	Count       int    `json:"count"`
	SamplePath  string `json:"samplePath"`
	SampleName  string `json:"sampleName"`
	NoSeason    int    `json:"noSeason"`
	NoEpisodeNo int    `json:"noEpisodeNumber"`
}

// report 一次扫描的完整结果。
type report struct {
	GeneratedAt       int64          `json:"generatedAt"`
	TimeZone          string         `json:"timeZone"`
	HostVersion       string         `json:"hostVersion"`
	Libraries         []string       `json:"libraries"`
	SeriesCount       int            `json:"seriesCount"`
	EpisodeCount      int            `json:"episodeCount"`      // 归到剧集下的单集数
	EnumeratedCount   int            `json:"enumeratedCount"`   // 枚举到的单集总数（含找不到剧集的）
	HostEpisodeCount  int            `json:"hostEpisodeCount"`  // 宿主按条目查询给出的单集总数（对账用）
	OrphanEpisodes    int            `json:"orphanEpisodes"`    // 找不到所属剧集的单集数
	IssueSeries       int            `json:"issueSeries"`       // 有问题或待确认的剧数
	IssueSeasons      int            `json:"issueSeasons"`      // 有问题或待确认的季数
	MissingEpisodes   int            `json:"missingEpisodes"`   // 确认缺失的集号总数
	DuplicateEpisodes int            `json:"duplicateEpisodes"` // 重复集号总数
	UnnumberedCount   int            `json:"unnumberedCount"`   // 没有集号的条目数
	PendingSeasons    int            `json:"pendingSeasons"`    // 有待确认项的季数
	PendingEpisodes   int            `json:"pendingEpisodes"`   // 待确认的集数（起始缺口 + 季间大缺口）
	Series            []seriesReport `json:"series"`
	Orphans           []orphanGroup  `json:"orphans"`
}

// buildSeasonReport 按季归并，找季内空洞、重复和无集号条目。
// 起始集号之前的缺口不在这里处理（要结合上一季判断是不是绝对集号）。
func buildSeasonReport(season int, eps []item) seasonReport {
	sr := seasonReport{Season: season, Count: len(eps), Present: []int{}, Missing: []int{}, Duplicates: []int{}}
	seen := map[int]int{}
	for _, e := range eps {
		if e.IndexNumber == nil {
			sr.NoNumber++
			continue
		}
		seen[*e.IndexNumber]++
	}
	if len(seen) == 0 {
		return sr
	}
	nums := make([]int, 0, len(seen))
	for n, c := range seen {
		nums = append(nums, n)
		if c > 1 {
			sr.Duplicates = append(sr.Duplicates, n)
		}
	}
	sort.Ints(nums)
	sort.Ints(sr.Duplicates)
	sr.Present = nums
	sr.Min, sr.Max = nums[0], nums[len(nums)-1]
	for i := 1; i < len(nums); i++ {
		for n := nums[i-1] + 1; n < nums[i]; n++ {
			sr.Missing = append(sr.Missing, n)
		}
	}
	return sr
}

// applyStartGaps 处理起始集号大于 1 的季，返回这部剧是否使用绝对集号。
//   - 集号接着上一季往上走（s.Min > prev.Max）：绝对集号。上一季末尾到本季开头之间只缺 1–3 集时算缺集，
//     缺口更大只标「待确认」（可能是整季缺失，也可能是编号本身不连续）。
//   - 否则本季应从 1 开始：只差 1–3 集算真的缺集；差得更多只标「待确认」，避免绝对集号虚报。
func applyStartGaps(seasons []seasonReport) bool {
	absolute := false
	var prev *seasonReport
	for i := range seasons {
		s := &seasons[i]
		if s.Season < 0 || s.Min == 0 {
			continue
		}
		if s.Min > 1 {
			switch {
			case prev != nil && s.Min > prev.Max:
				absolute = true
				if gap := s.Min - prev.Max - 1; gap <= startGapLimit {
					for n := prev.Max + 1; n < s.Min; n++ {
						s.Missing = append(s.Missing, n)
					}
				} else {
					s.PendingGap = gap
				}
			case s.Min-1 <= startGapLimit:
				for n := 1; n < s.Min; n++ {
					s.Missing = append(s.Missing, n)
				}
			default:
				s.StartOffset = s.Min - 1
				if prev != nil {
					absolute = true
				}
			}
			sort.Ints(s.Missing)
		}
		prev = s
	}
	return absolute
}

// buildSeriesReport 把一部剧的单集按季归并。ignoreSpecials 为真时跳过第 0 季。
func buildSeriesReport(s item, eps []item, library string, ignoreSpecials bool) seriesReport {
	sr := seriesReport{SeriesID: s.ID, Name: s.Name, TmdbID: s.ProviderIDs["Tmdb"], Library: library, Year: s.ProductionYear, Path: s.Path, EpisodeCount: len(eps), Seasons: []seasonReport{}}
	bySeason := map[int][]item{}
	for _, e := range eps {
		season := -1
		if e.ParentIndexNumber != nil {
			season = *e.ParentIndexNumber
		}
		if ignoreSpecials && season == 0 {
			continue
		}
		bySeason[season] = append(bySeason[season], e)
	}
	seasons := make([]int, 0, len(bySeason))
	for k := range bySeason {
		seasons = append(seasons, k)
	}
	sort.Ints(seasons)
	for _, season := range seasons {
		sr.Seasons = append(sr.Seasons, buildSeasonReport(season, bySeason[season]))
	}
	sr.AbsoluteNumbering = applyStartGaps(sr.Seasons)
	for _, se := range sr.Seasons {
		if se.HasIssue() {
			sr.IssueCount++
		}
	}
	return sr
}

// summarize 汇总整份报告的计数。
func summarize(rep *report) {
	rep.SeriesCount = len(rep.Series)
	for _, s := range rep.Series {
		rep.EpisodeCount += s.EpisodeCount
		if s.IssueCount > 0 {
			rep.IssueSeries++
		}
		rep.IssueSeasons += s.IssueCount
		for _, se := range s.Seasons {
			rep.MissingEpisodes += len(se.Missing)
			rep.DuplicateEpisodes += len(se.Duplicates)
			rep.UnnumberedCount += se.NoNumber
			if se.StartOffset > 0 || se.PendingGap > 0 {
				rep.PendingSeasons++
				rep.PendingEpisodes += se.StartOffset + se.PendingGap
			}
		}
	}
	for _, o := range rep.Orphans {
		rep.OrphanEpisodes += o.Count
	}
}
