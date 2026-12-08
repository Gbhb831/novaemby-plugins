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

	MultiVersion []int `json:"multiVersion"` // 同一集有多个版本（多条目或多个媒体源）

	// 阶段 2：外部数据源比对（未启用外部数据源时为空）
	Expected          []int `json:"expected"`          // 外部数据源里已播出的集号
	SourceMissing     []int `json:"sourceMissing"`     // 外部有、库里没有的集号
	SourceExtra       []int `json:"sourceExtra"`       // 库里有、外部没有的集号
	NumberingMismatch bool  `json:"numberingMismatch"` // 库内编号与外部不一致（结果待确认）
}

// HasIssue 这一季是否有问题或待确认项（库内编号层面）。
func (s seasonReport) HasIssue() bool {
	return len(s.Missing) > 0 || len(s.Duplicates) > 0 || s.NoNumber > 0 || s.StartOffset > 0 || s.PendingGap > 0
}

// HasSourceIssue 这一季是否有外部数据源层面发现的问题。
func (s seasonReport) HasSourceIssue() bool {
	return len(s.SourceMissing) > 0 || s.NumberingMismatch
}

// sourceInfo 一部剧的外部数据源比对概况。
type sourceInfo struct {
	Source         string `json:"source"` // tmdb / tvmaze
	ID             string `json:"id"`
	Name           string `json:"name"`
	Checked        bool   `json:"checked"` // 是否成功查到
	Error          string `json:"error,omitempty"`
	FromCache      bool   `json:"fromCache"`
	ExpectedTotal  int    `json:"expectedTotal"`  // 外部已播出集数合计
	MissingSeasons []int  `json:"missingSeasons"` // 外部有、库里整季没有
	Pending        bool   `json:"pending"`        // 存在编号不一致，结论待确认
}

// seriesReport 一部剧的检查结果。
type seriesReport struct {
	SeriesID          string         `json:"seriesId"`
	Name              string         `json:"name"`
	TmdbID            string         `json:"tmdbId"`
	ImdbID            string         `json:"imdbId"`
	TvdbID            string         `json:"tvdbId"`
	Library           string         `json:"library"`
	Year              int            `json:"year"`
	Path              string         `json:"path"`
	EpisodeCount      int            `json:"episodeCount"`
	IssueCount        int            `json:"issueCount"`        // 有问题或待确认的季数
	AbsoluteNumbering bool           `json:"absoluteNumbering"` // 各季集号连续递增（绝对集号）
	Seasons           []seasonReport `json:"seasons"`
	Source            *sourceInfo    `json:"source,omitempty"`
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

	// 阶段 2：外部数据源
	SourceName            string `json:"sourceName"`            // off / tmdb / tvmaze
	SourceNote            string `json:"sourceNote,omitempty"`  // 外部数据源没启用的原因
	SourceChecked         int    `json:"sourceChecked"`         // 成功查到的剧数
	SourceErrors          int    `json:"sourceErrors"`          // 查询失败的剧数
	SourceUnmatched       int    `json:"sourceUnmatched"`       // 外部数据源里没有的剧数
	SourceMissingEpisodes int    `json:"sourceMissingEpisodes"` // 外部显示缺、且编号一致的集数
	SourcePendingEpisodes int    `json:"sourcePendingEpisodes"` // 外部显示缺、但编号不一致（待确认）
	SourceMissingSeasons  int    `json:"sourceMissingSeasons"`  // 整季缺失的季数
}

// buildSeasonReport 按季归并，找季内空洞、重复、无集号条目和多版本。
// 起始集号之前的缺口不在这里处理（要结合上一季判断是不是绝对集号）。
func buildSeasonReport(season int, eps []item) seasonReport {
	sr := seasonReport{Season: season, Count: len(eps), Present: []int{}, Missing: []int{}, Duplicates: []int{}, MultiVersion: []int{}}
	seen := map[int]int{}
	versions := map[int]int{}
	for _, e := range eps {
		if e.IndexNumber == nil {
			sr.NoNumber++
			continue
		}
		seen[*e.IndexNumber]++
		if n := len(e.MediaSources); n > 1 {
			versions[*e.IndexNumber] += n
		} else {
			versions[*e.IndexNumber]++
		}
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
	for _, n := range nums {
		if versions[n] > 1 {
			sr.MultiVersion = append(sr.MultiVersion, n)
		}
	}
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
	sr := seriesReport{SeriesID: s.ID, Name: s.Name, TmdbID: s.ProviderIDs["Tmdb"], ImdbID: s.ProviderIDs["Imdb"], TvdbID: s.ProviderIDs["Tvdb"], Library: library, Year: s.ProductionYear, Path: s.Path, EpisodeCount: len(eps), Seasons: []seasonReport{}}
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

// applySource 把外部数据源的「应有集数」和库内实际情况比对。
// 规则：外部已播出的集号在库里没有 → 记为外部缺集；库里有、外部没有的集号超过库里一半 → 判为编号不一致，
// 这时结论只作「待确认」，不计入确认缺集。外部有、库里整季没有 → 记为整季缺失。
func applySource(sr *seriesReport, show *sourceShow, fromCache bool) {
	info := &sourceInfo{Source: show.Source, ID: show.ID, Name: show.Name, Checked: true, FromCache: fromCache, MissingSeasons: []int{}}
	bySeason := map[int]*seasonReport{}
	for i := range sr.Seasons {
		bySeason[sr.Seasons[i].Season] = &sr.Seasons[i]
	}
	for _, ss := range show.Seasons {
		if ss.Season < 1 {
			continue
		}
		info.ExpectedTotal += len(ss.Aired)
		se := bySeason[ss.Season]
		if se == nil || len(se.Present) == 0 {
			if len(ss.Aired) > 0 {
				info.MissingSeasons = append(info.MissingSeasons, ss.Season)
			}
			continue
		}
		se.Expected = append([]int{}, ss.Aired...)
		present := map[int]bool{}
		for _, n := range se.Present {
			present[n] = true
		}
		for _, n := range ss.Aired {
			if !present[n] {
				se.SourceMissing = append(se.SourceMissing, n)
			}
		}
		expected := map[int]bool{}
		for _, n := range ss.Aired {
			expected[n] = true
		}
		for _, n := range se.Present {
			if !expected[n] {
				se.SourceExtra = append(se.SourceExtra, n)
			}
		}
		sort.Ints(se.SourceMissing)
		sort.Ints(se.SourceExtra)
		if len(se.SourceExtra)*2 > len(se.Present) {
			se.NumberingMismatch = true
			info.Pending = true
		}
	}
	sort.Ints(info.MissingSeasons)
	sr.Source = info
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
	for _, s := range rep.Series {
		if s.Source == nil {
			continue
		}
		if s.Source.Error != "" {
			rep.SourceErrors++
			continue
		}
		if !s.Source.Checked {
			rep.SourceUnmatched++
			continue
		}
		rep.SourceChecked++
		rep.SourceMissingSeasons += len(s.Source.MissingSeasons)
		for _, se := range s.Seasons {
			if se.NumberingMismatch {
				rep.SourcePendingEpisodes += len(se.SourceMissing)
			} else {
				rep.SourceMissingEpisodes += len(se.SourceMissing)
			}
		}
	}
}
