package main

import "testing"

func TestNormTitle(t *testing.T) {
	cases := []struct{ in, want string }{
		{"权力的游戏 第一季", "权力的游戏第一季"},
		{"Nailed It! (2018)", "nailedit2018"},
		{"0.5的男人", "05的男人"},
		{"", ""},
	}
	for _, c := range cases {
		if got := normTitle(c.in); got != c.want {
			t.Errorf("normTitle(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCnToNum(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"一", 1}, {"十", 10}, {"十一", 11}, {"二十一", 21}, {"两", 2}, {"3", 3},
	}
	for _, c := range cases {
		if got := cnToNum(c.in); got != c.want {
			t.Errorf("cnToNum(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestStripSeason(t *testing.T) {
	cases := []struct {
		in       string
		wantBase string
		wantN    int
	}{
		{"权力的游戏 第一季", "权力的游戏", 1},
		{"怪奇物语 第三季", "怪奇物语", 3},
		{"某剧 第十一季", "某剧", 11},
		{"Show Season 2", "Show", 2},
		{"某剧 S03", "某剧", 3},
		{"肖申克的救赎", "肖申克的救赎", 0},
		{"S01E02", "S01E02", 0}, // 集编号不是季号
	}
	for _, c := range cases {
		base, n := stripSeason(c.in)
		if base != c.wantBase || n != c.wantN {
			t.Errorf("stripSeason(%q) = (%q, %d), want (%q, %d)", c.in, base, n, c.wantBase, c.wantN)
		}
	}
}

func testItems() []item {
	return []item{
		{ID: "100", Name: "007：大战皇家赌场", Type: "Movie", ProductionYear: 2006, ProviderIDs: map[string]string{"Douban": "1418190", "Imdb": "tt0381061", "Tmdb": "36557"}},
		{ID: "200", Name: "菜鸟烘焙大赛", Type: "Series", ProductionYear: 2018, ProviderIDs: map[string]string{"Imdb": "tt7779100", "Tmdb": "77791"}},
		{ID: "300", Name: "肖申克的救赎", Type: "Movie", ProductionYear: 1994, ProviderIDs: map[string]string{"Tmdb": "278"}},
		{ID: "400", Name: "某综艺", Type: "Series", ProductionYear: 2020, ProviderIDs: map[string]string{}},
	}
}

func TestMatchSubject(t *testing.T) {
	idx := buildIndex(testItems())

	// 1) 豆瓣 ID 直接命中
	r := matchSubject(idx, subject{ID: "1418190", Title: "007：大战皇家赌场", Year: "2006"}, "")
	if r.ItemID != "100" || r.Via != "douban-id" {
		t.Errorf("douban-id 匹配 = %+v", r)
	}
	// 2) IMDb 命中
	r = matchSubject(idx, subject{ID: "999", Title: "Nailed It!", Year: "2018", Subtype: "tv"}, "tt7779100")
	if r.ItemID != "200" || r.Via != "imdb" {
		t.Errorf("imdb 匹配 = %+v", r)
	}
	// 3) 片名+年份兜底（没有 IMDb 的国产片）
	r = matchSubject(idx, subject{ID: "888", Title: "肖申克的救赎", Year: "1994"}, "")
	if r.ItemID != "300" || r.Via != "name-year" {
		t.Errorf("name-year 匹配 = %+v", r)
	}
	// 4) 剧集季号
	r = matchSubject(idx, subject{ID: "777", Title: "菜鸟烘焙大赛 第一季", Year: "2018", Subtype: "tv"}, "")
	if r.ItemID != "200" || r.Season != 1 {
		t.Errorf("季匹配 = %+v", r)
	}
	// 5) 年份差 1 以内可兜底
	r = matchSubject(idx, subject{ID: "666", Title: "某综艺", Year: "2021"}, "")
	if r.ItemID != "400" {
		t.Errorf("年份±1 匹配 = %+v", r)
	}
	// 6) 完全对不上
	r = matchSubject(idx, subject{ID: "555", Title: "不存在的片", Year: "2000"}, "")
	if r.ItemID != "" {
		t.Errorf("不应匹配 = %+v", r)
	}
}

func TestPickSuggest(t *testing.T) {
	cands := []suggestItem{
		{ID: "1", Title: "菜鸟烘焙大赛 第二季", Year: "2019", Type: "movie"},
		{ID: "2", Title: "菜鸟烘焙大赛 第一季", Year: "2018", Type: "movie"},
		{ID: "3", Title: "别的节目", Year: "2018", Type: "movie"},
		{ID: "4", Title: "菜鸟烘焙大赛 第一季", Year: "2005", Type: "movie"},
	}
	got := pickSuggest(cands, "菜鸟烘焙大赛", 2018)
	if len(got) == 0 || got[0].ID != "2" {
		t.Errorf("pickSuggest = %+v", got)
	}
	for _, g := range got {
		if g.ID == "3" || g.ID == "4" {
			t.Errorf("不应入选：%+v", g)
		}
	}
}
