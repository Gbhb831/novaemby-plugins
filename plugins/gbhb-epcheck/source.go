// 外部数据源：查一部剧「应该有多少集」（阶段 2）。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// errSourceNotFound 外部数据源里没有这部剧。
var errSourceNotFound = errors.New("外部数据源里没有这部剧")

// sourceQuery 一部剧可用于外部查询的 ID。
type sourceQuery struct {
	Tmdb string
	Imdb string
	Tvdb string
}

// sourceSeason 外部数据源里的一季。
type sourceSeason struct {
	Season  int   `json:"season"`
	Aired   []int `json:"aired"`   // 已播出的集号
	Unknown []int `json:"unknown"` // 没有播出日期的集号（不算缺）
}

// sourceShow 外部数据源里的一部剧。
type sourceShow struct {
	Source    string         `json:"source"`
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	FetchedAt int64          `json:"fetchedAt"`
	Seasons   []sourceSeason `json:"seasons"`
}

// sourceFetcher 外部数据源接口。
type sourceFetcher interface {
	name() string
	// fetch 查不到返回 (nil, nil)；出错返回 error。
	fetch(ctx context.Context, q sourceQuery, today string) (*sourceShow, error)
}

// httpJSON 访问 JSON 接口（走宿主注入的代理环境变量）。
type httpJSON struct {
	hc    *http.Client
	delay time.Duration
}

func newHTTPJSON(delay time.Duration) *httpJSON {
	return &httpJSON{hc: &http.Client{Timeout: 30 * time.Second}, delay: delay}
}

func (c *httpJSON) get(ctx context.Context, base, path string, q url.Values, out any) error {
	if c.delay > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(c.delay):
		}
	}
	u := strings.TrimRight(base, "/") + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	const maxAttempts = 4
	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "application/json")
		res, err := c.hc.Do(req)
		if err != nil {
			return err
		}
		if res.StatusCode == http.StatusTooManyRequests && attempt < maxAttempts {
			res.Body.Close()
			wait := time.Duration(attempt) * 2 * time.Second
			if v := res.Header.Get("Retry-After"); v != "" {
				if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 30 {
					wait = time.Duration(n) * time.Second
				}
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
			continue
		}
		defer res.Body.Close()
		switch {
		case res.StatusCode == http.StatusNotFound:
			return errSourceNotFound
		case res.StatusCode != http.StatusOK:
			return fmt.Errorf("%s 返回 %d", path, res.StatusCode)
		}
		if out == nil {
			return nil
		}
		return json.NewDecoder(res.Body).Decode(out)
	}
}

// ───── TMDB ─────

type tmdbFetcher struct {
	c    *httpJSON
	base string
	key  string
}

func (f *tmdbFetcher) name() string { return "tmdb" }

func (f *tmdbFetcher) fetch(ctx context.Context, q sourceQuery, today string) (*sourceShow, error) {
	if q.Tmdb == "" {
		return nil, nil
	}
	var detail struct {
		Name    string `json:"name"`
		Seasons []struct {
			SeasonNumber int `json:"season_number"`
			EpisodeCount int `json:"episode_count"`
		} `json:"seasons"`
	}
	params := url.Values{"api_key": {f.key}, "language": {"zh-CN"}}
	if err := f.c.get(ctx, f.base, "/3/tv/"+q.Tmdb, params, &detail); err != nil {
		if errors.Is(err, errSourceNotFound) {
			return nil, nil
		}
		return nil, err
	}
	show := &sourceShow{Source: "tmdb", ID: q.Tmdb, Name: detail.Name, FetchedAt: time.Now().Unix(), Seasons: []sourceSeason{}}
	for _, se := range detail.Seasons {
		if se.SeasonNumber < 1 || se.EpisodeCount == 0 {
			continue
		}
		var sd struct {
			Episodes []struct {
				EpisodeNumber int    `json:"episode_number"`
				AirDate       string `json:"air_date"`
			} `json:"episodes"`
		}
		if err := f.c.get(ctx, f.base, fmt.Sprintf("/3/tv/%s/season/%d", q.Tmdb, se.SeasonNumber), url.Values{"api_key": {f.key}}, &sd); err != nil {
			if errors.Is(err, errSourceNotFound) {
				continue
			}
			return nil, err
		}
		ss := sourceSeason{Season: se.SeasonNumber, Aired: []int{}, Unknown: []int{}}
		for _, e := range sd.Episodes {
			switch {
			case e.AirDate == "":
				ss.Unknown = append(ss.Unknown, e.EpisodeNumber)
			case e.AirDate <= today:
				ss.Aired = append(ss.Aired, e.EpisodeNumber)
			}
		}
		sort.Ints(ss.Aired)
		sort.Ints(ss.Unknown)
		show.Seasons = append(show.Seasons, ss)
	}
	sort.Slice(show.Seasons, func(i, j int) bool { return show.Seasons[i].Season < show.Seasons[j].Season })
	return show, nil
}

// ───── TVmaze ─────

type tvmazeFetcher struct {
	c    *httpJSON
	base string
}

func (f *tvmazeFetcher) apiBase() string {
	if f.base != "" {
		return f.base
	}
	return tvmazeBase
}

func (f *tvmazeFetcher) name() string { return "tvmaze" }

func (f *tvmazeFetcher) fetch(ctx context.Context, q sourceQuery, today string) (*sourceShow, error) {
	var found struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	got := false
	for _, lookup := range []struct{ key, val string }{{"imdb", q.Imdb}, {"thetvdb", q.Tvdb}} {
		if lookup.val == "" {
			continue
		}
		err := f.c.get(ctx, f.apiBase(), "/lookup/shows", url.Values{lookup.key: {lookup.val}}, &found)
		if err == nil {
			got = true
			break
		}
		if !errors.Is(err, errSourceNotFound) {
			return nil, err
		}
	}
	if !got {
		return nil, nil
	}
	var eps []struct {
		Season  int    `json:"season"`
		Number  int    `json:"number"`
		AirDate string `json:"airdate"`
	}
	if err := f.c.get(ctx, f.apiBase(), fmt.Sprintf("/shows/%d/episodes", found.ID), nil, &eps); err != nil {
		if errors.Is(err, errSourceNotFound) {
			return nil, nil
		}
		return nil, err
	}
	bySeason := map[int]*sourceSeason{}
	for _, e := range eps {
		if e.Season < 1 {
			continue
		}
		ss := bySeason[e.Season]
		if ss == nil {
			ss = &sourceSeason{Season: e.Season, Aired: []int{}, Unknown: []int{}}
			bySeason[e.Season] = ss
		}
		switch {
		case e.AirDate == "":
			ss.Unknown = append(ss.Unknown, e.Number)
		case e.AirDate <= today:
			ss.Aired = append(ss.Aired, e.Number)
		}
	}
	show := &sourceShow{Source: "tvmaze", ID: fmt.Sprint(found.ID), Name: found.Name, FetchedAt: time.Now().Unix(), Seasons: []sourceSeason{}}
	for _, ss := range bySeason {
		sort.Ints(ss.Aired)
		sort.Ints(ss.Unknown)
		show.Seasons = append(show.Seasons, *ss)
	}
	sort.Slice(show.Seasons, func(i, j int) bool { return show.Seasons[i].Season < show.Seasons[j].Season })
	return show, nil
}

const tvmazeBase = "https://api.tvmaze.com"

// ───── 缓存 ─────

// sourceCache 外部数据源结果缓存（避免每次扫描都联网）。键由调用方给（数据源 + 查询 ID）。
type sourceCache struct {
	mu      sync.Mutex
	path    string
	entries map[string]sourceShow
}

func loadSourceCache(path string) *sourceCache {
	c := &sourceCache{path: path, entries: map[string]sourceShow{}}
	b, err := os.ReadFile(path)
	if err != nil {
		return c
	}
	if err := json.Unmarshal(b, &c.entries); err != nil {
		c.entries = map[string]sourceShow{}
	}
	return c
}

// get 取缓存；ttlDays <= 0 表示不用缓存。
func (c *sourceCache) get(key string, ttlDays int, now int64) (*sourceShow, bool) {
	if ttlDays <= 0 {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if now-s.FetchedAt > int64(ttlDays)*86400 {
		return nil, false
	}
	return &s, true
}

func (c *sourceCache) put(key string, show *sourceShow) {
	if show == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = *show
}

func (c *sourceCache) save() error {
	c.mu.Lock()
	snapshot := make(map[string]sourceShow, len(c.entries))
	for k, v := range c.entries {
		snapshot[k] = v
	}
	c.mu.Unlock()
	b, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, c.path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
