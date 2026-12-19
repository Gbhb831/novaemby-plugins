// 条目匹配：豆瓣条目 → 库内电影/剧集。
// 优先级：条目自带豆瓣 ID > IMDb 号 > 片名+年份。剧集按季匹配。
package main

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// libIndex 库内条目的查找索引。
type libIndex struct {
	byID       map[string]*item
	byDouban   map[string]*item
	byImdb     map[string]*item
	byTmdb     map[string]*item
	byNameYear map[string][]*item
	byName     map[string][]*item
}

func buildIndex(items []item) *libIndex {
	idx := &libIndex{
		byID:       map[string]*item{},
		byDouban:   map[string]*item{},
		byImdb:     map[string]*item{},
		byTmdb:     map[string]*item{},
		byNameYear: map[string][]*item{},
		byName:     map[string][]*item{},
	}
	for i := range items {
		it := &items[i]
		idx.byID[it.ID] = it
		if v := it.provider("Douban"); v != "" {
			idx.byDouban[v] = it
		}
		if v := it.provider("Imdb"); v != "" {
			idx.byImdb[strings.ToLower(v)] = it
		}
		if v := it.provider("Tmdb"); v != "" {
			idx.byTmdb[v] = it
		}
		n := normTitle(it.Name)
		if n == "" {
			continue
		}
		if it.ProductionYear > 0 {
			k := n + "|" + strconv.Itoa(it.ProductionYear)
			idx.byNameYear[k] = append(idx.byNameYear[k], it)
		}
		idx.byName[n] = append(idx.byName[n], it)
	}
	return idx
}

// normTitle 规范化片名：小写、只留字母数字和 CJK 文字。
func normTitle(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var (
	reSeasonCN = regexp.MustCompile(`第\s*([0-9一二三四五六七八九十百零两]+)\s*[季部]`)
	reSeasonEN = regexp.MustCompile(`(?i)season\s*(\d{1,2})|\bs(\d{1,2})\b`)
	cnNum      = map[rune]int{'零': 0, '一': 1, '二': 2, '两': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9}
)

// cnToNum 中文数字转整数（支持到九十九，足够季号用）。
func cnToNum(s string) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	if s == "十" {
		return 10
	}
	total, cur := 0, 0
	for _, r := range s {
		if r == '十' {
			if cur == 0 {
				cur = 1
			}
			total += cur * 10
			cur = 0
			continue
		}
		if v, ok := cnNum[r]; ok {
			cur = v
		}
	}
	return total + cur
}

// stripSeason 从豆瓣标题里拆出季号："权力的游戏 第一季" → ("权力的游戏", 1)。
// 没有季号返回 (原标题, 0)。
func stripSeason(title string) (string, int) {
	if m := reSeasonCN.FindStringSubmatchIndex(title); m != nil {
		n := cnToNum(title[m[2]:m[3]])
		if n > 0 && n < 100 {
			base := strings.TrimSpace(title[:m[0]] + " " + title[m[1]:])
			return strings.TrimSpace(base), n
		}
	}
	if m := reSeasonEN.FindStringSubmatchIndex(title); m != nil {
		g := 2
		if m[2] < 0 {
			g = 4
		}
		if m[g] >= 0 {
			n, _ := strconv.Atoi(title[m[g]:m[g+1]])
			if n > 0 && n < 100 {
				base := strings.TrimSpace(title[:m[0]] + " " + title[m[1]:])
				return strings.TrimSpace(base), n
			}
		}
	}
	return title, 0
}

// matchResult 一次匹配的结果。
type matchResult struct {
	ItemID string
	Season int // 0 = 整部（电影或整剧）
	Via    string
}

// matchSubject 把一个豆瓣条目匹配到库内条目。knownImdb 为已缓存的 IMDb 号（可空）。
func matchSubject(idx *libIndex, s subject, knownImdb string) matchResult {
	id := string(s.ID)
	if it := idx.byDouban[id]; it != nil {
		return matchResult{ItemID: it.ID, Via: "douban-id"}
	}
	if knownImdb != "" {
		if it := idx.byImdb[strings.ToLower(knownImdb)]; it != nil {
			return matchResult{ItemID: it.ID, Via: "imdb"}
		}
	}
	// 片名+年份兜底
	base, season := stripSeason(s.Title)
	n := normTitle(base)
	if n == "" {
		return matchResult{}
	}
	year, _ := strconv.Atoi(string(s.Year))
	wantTV := s.tv() || season > 0
	var candidates []*item
	if year > 0 {
		candidates = append(candidates, idx.byNameYear[n+"|"+strconv.Itoa(year)]...)
		if len(candidates) == 0 {
			candidates = append(candidates, idx.byNameYear[n+"|"+strconv.Itoa(year-1)]...)
			candidates = append(candidates, idx.byNameYear[n+"|"+strconv.Itoa(year+1)]...)
		}
	}
	if len(candidates) == 0 {
		for _, it := range idx.byName[n] {
			if year == 0 || it.ProductionYear == 0 || abs(it.ProductionYear-year) <= 1 {
				candidates = append(candidates, it)
			}
		}
	}
	if len(candidates) == 0 {
		return matchResult{}
	}
	best := candidates[0]
	for _, it := range candidates {
		if score(it, year, wantTV) > score(best, year, wantTV) {
			best = it
		}
	}
	res := matchResult{ItemID: best.ID, Via: "name-year"}
	if season > 0 && strings.EqualFold(best.Type, "Series") {
		res.Season = season
	}
	return res
}

func score(it *item, year int, wantTV bool) int {
	s := 0
	if year > 0 && it.ProductionYear == year {
		s += 2
	}
	if wantTV && strings.EqualFold(it.Type, "Series") {
		s += 4
	}
	if !wantTV && strings.EqualFold(it.Type, "Movie") {
		s += 4
	}
	return s
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// pickSuggest 从搜索建议里挑最可能的豆瓣条目（回写时用），按相似度排序。
// 候选标题先去掉季号再比；返回的候选调用方可再用条目页 IMDb 校验。
func pickSuggest(cands []suggestItem, name string, year int) []suggestItem {
	n := normTitle(name)
	type scored struct {
		c suggestItem
		s int
	}
	var list []scored
	for _, c := range cands {
		if c.Type != "" && !strings.EqualFold(c.Type, "movie") {
			continue
		}
		base, _ := stripSeason(c.Title)
		cn := normTitle(base)
		y, _ := strconv.Atoi(string(c.Year))
		if year > 0 && y > 0 && abs(y-year) > 1 {
			continue
		}
		s := 0
		if cn == n {
			s = 2
		} else if strings.Contains(cn, n) || strings.Contains(n, cn) {
			s = 1
		} else {
			continue
		}
		if year > 0 && y == year {
			s++
		}
		list = append(list, scored{c, s})
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].s > list[j].s })
	out := make([]suggestItem, 0, len(list))
	for _, x := range list {
		out = append(out, x.c)
	}
	return out
}
