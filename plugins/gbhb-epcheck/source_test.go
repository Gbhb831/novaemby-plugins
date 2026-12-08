package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestTMDBFetch(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/3/tv/123", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("api_key") != "k" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name": "测试剧",
			"seasons": []map[string]any{
				{"season_number": 0, "episode_count": 2},
				{"season_number": 1, "episode_count": 3},
				{"season_number": 2, "episode_count": 2},
			},
		})
	})
	mux.HandleFunc("/3/tv/123/season/1", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"episodes": []map[string]any{
			{"episode_number": 1, "air_date": "2020-01-01"},
			{"episode_number": 2, "air_date": "2020-01-08"},
			{"episode_number": 3, "air_date": "2999-01-01"}, // 未播出
		}})
	})
	mux.HandleFunc("/3/tv/123/season/2", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"episodes": []map[string]any{
			{"episode_number": 1, "air_date": ""}, // 没有播出日期
			{"episode_number": 2, "air_date": "2021-01-01"},
		}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	f := &tmdbFetcher{c: newHTTPJSON(0), base: srv.URL, key: "k"}
	show, err := f.fetch(context.Background(), sourceQuery{Tmdb: "123"}, "2024-01-01")
	if err != nil {
		t.Fatal(err)
	}
	if show.Source != "tmdb" || show.ID != "123" || show.Name != "测试剧" {
		t.Fatalf("基本信息不对：%+v", show)
	}
	if len(show.Seasons) != 2 { // 第 0 季被跳过
		t.Fatalf("应只有 2 季，实际 %d", len(show.Seasons))
	}
	if len(show.Seasons[0].Aired) != 2 || show.Seasons[0].Aired[1] != 2 {
		t.Fatalf("未播出的集不应算已播出：%v", show.Seasons[0].Aired)
	}
	if len(show.Seasons[1].Unknown) != 1 || show.Seasons[1].Unknown[0] != 1 {
		t.Fatalf("没有播出日期的集应记为未知：%v", show.Seasons[1].Unknown)
	}

	// 没有 TMDB ID：直接返回 nil
	if show, err := f.fetch(context.Background(), sourceQuery{}, "2024-01-01"); show != nil || err != nil {
		t.Fatalf("没有 ID 时应返回 nil, nil，实际 %+v %v", show, err)
	}
	// 404：当作查不到
	if show, err := f.fetch(context.Background(), sourceQuery{Tmdb: "999"}, "2024-01-01"); show != nil || err != nil {
		t.Fatalf("404 应返回 nil, nil，实际 %+v %v", show, err)
	}
}

func TestTVmazeFetch(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/lookup/shows", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("imdb") == "tt1" {
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 7, "name": "迷宫"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("/shows/7/episodes", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"season": 0, "number": 1, "airdate": "2019-01-01"},
			{"season": 1, "number": 1, "airdate": "2020-01-01"},
			{"season": 1, "number": 2, "airdate": "2020-01-08"},
			{"season": 1, "number": 3, "airdate": "2999-01-01"},
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	f := &tvmazeFetcher{c: newHTTPJSON(0), base: srv.URL}
	show, err := f.fetch(context.Background(), sourceQuery{Imdb: "tt1"}, "2024-01-01")
	if err != nil {
		t.Fatal(err)
	}
	if show.Source != "tvmaze" || show.ID != "7" || len(show.Seasons) != 1 {
		t.Fatalf("结果不对：%+v", show)
	}
	if len(show.Seasons[0].Aired) != 2 {
		t.Fatalf("应只有 2 集已播出：%v", show.Seasons[0].Aired)
	}
	// 两个 ID 都查不到
	if show, err := f.fetch(context.Background(), sourceQuery{Imdb: "tt2", Tvdb: "9"}, "2024-01-01"); show != nil || err != nil {
		t.Fatalf("查不到应返回 nil, nil，实际 %+v %v", show, err)
	}
}

func TestSourceCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "source-cache.json")
	c := loadSourceCache(path)
	if _, ok := c.get("tmdb:1", 7, 1000); ok {
		t.Fatal("空缓存不应命中")
	}
	c.put("tmdb:1", &sourceShow{Source: "tmdb", ID: "1", Name: "剧", FetchedAt: 1000, Seasons: []sourceSeason{{Season: 1, Aired: []int{1, 2}}}})
	if show, ok := c.get("tmdb:1", 7, 1000); !ok || show.Name != "剧" {
		t.Fatalf("应命中缓存：%+v %v", show, ok)
	}
	if _, ok := c.get("tmdb:1", 7, 1000+8*86400); ok {
		t.Fatal("超过有效期不应命中")
	}
	if _, ok := c.get("tmdb:1", 0, 1000); ok {
		t.Fatal("ttlDays=0 时不应使用缓存")
	}
	if err := c.save(); err != nil {
		t.Fatal(err)
	}
	c2 := loadSourceCache(path)
	if show, ok := c2.get("tmdb:1", 7, 1000); !ok || len(show.Seasons) != 1 || len(show.Seasons[0].Aired) != 2 {
		t.Fatalf("重新读入后应命中：%+v %v", show, ok)
	}
}
