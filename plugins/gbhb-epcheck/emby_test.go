package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// fakeHost 模拟宿主的 Emby 兼容接口。
func fakeHost(t *testing.T, totalEpisodes int) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/emby/Library/VirtualFolders", func(w http.ResponseWriter, r *http.Request) {
		_ = r.URL.Query()
		if r.Header.Get("X-Emby-Token") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode([]library{
			{ID: "lib1", Name: "国产剧集", CollectionType: "tvshows"},
			{ID: "lib2", Name: "华语电影", CollectionType: "movies"},
		})
	})
	mux.HandleFunc("/emby/Items/Counts", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]int{"EpisodeCount": totalEpisodes})
	})
	mux.HandleFunc("/emby/Items", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		start, _ := strconv.Atoi(q.Get("StartIndex"))
		limit, _ := strconv.Atoi(q.Get("Limit"))
		var items []item
		total := 0
		switch q.Get("IncludeItemTypes") {
		case "Series":
			total = 2
			all := []item{
				{ID: "s1", Name: "剧一", ProviderIDs: map[string]string{"Tmdb": "1"}, Path: "/strm/s1"},
				{ID: "s2", Name: "剧二", ProviderIDs: map[string]string{"Tmdb": "2"}, Path: "/strm/s2"},
			}
			if start < len(all) {
				items = all[start:]
			}
		case "Episode":
			// s1：第 1 季 1、2、4（缺 3）；s2：第 1 季 1
			all := []item{ep(1, 1), ep(1, 2), ep(1, 4), ep(1, 1)}
			for i := range all {
				all[i].SeriesID = "s1"
				if i == 3 {
					all[i].SeriesID = "s2"
				}
			}
			total = len(all)
			if start < len(all) {
				items = all[start:]
			}
		}
		if len(items) > limit {
			items = items[:limit]
		}
		_ = json.NewEncoder(w).Encode(itemsPage{Items: items, TotalRecordCount: total})
	})
	return httptest.NewServer(mux)
}

func TestHostClientEnumerates(t *testing.T) {
	srv := fakeHost(t, 4)
	defer srv.Close()
	c := newHostClient(srv.URL, "key")
	ctx := context.Background()

	libs, err := c.tvLibraries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(libs) != 1 || libs[0].ID != "lib1" {
		t.Fatalf("应只返回剧集库，实际 %+v", libs)
	}
	series, err := c.series(ctx, "lib1")
	if err != nil || len(series) != 2 {
		t.Fatalf("剧集枚举不对：%v %+v", err, series)
	}
	eps, err := c.episodes(ctx, "lib1")
	if err != nil || len(eps) != 4 {
		t.Fatalf("单集枚举不对：%v %d", err, len(eps))
	}
	if n, err := c.hostEpisodeCount(ctx); err != nil || n != 4 {
		t.Fatalf("对账计数不对：%v %d", err, n)
	}
}

func TestHostClientPaging(t *testing.T) {
	// 1200 集、每页 500：应分三页取完
	mux := http.NewServeMux()
	mux.HandleFunc("/emby/Items", func(w http.ResponseWriter, r *http.Request) {
		start, _ := strconv.Atoi(r.URL.Query().Get("StartIndex"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("Limit"))
		total := 1200
		var items []item
		for i := start; i < start+limit && i < total; i++ {
			items = append(items, ep(1, i+1))
		}
		_ = json.NewEncoder(w).Encode(itemsPage{Items: items, TotalRecordCount: total})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	eps, err := newHostClient(srv.URL, "key").episodes(context.Background(), "lib1")
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 1200 {
		t.Fatalf("应取满 1200 集，实际 %d", len(eps))
	}
	if *eps[1199].IndexNumber != 1200 {
		t.Fatalf("最后一集集号应为 1200，实际 %d", *eps[1199].IndexNumber)
	}
}

func TestHostClientErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	if _, err := newHostClient(srv.URL, "bad").tvLibraries(context.Background()); err == nil {
		t.Fatal("401 应返回错误")
	}
	if _, err := newHostClient(srv.URL, "").tvLibraries(context.Background()); err == nil {
		t.Fatal("没有密钥应返回错误")
	}
	if _, err := newHostClient("", "key").tvLibraries(context.Background()); err == nil {
		t.Fatal("没有地址应返回错误")
	}
	_ = fmt.Sprint() // 保持 fmt 引用（错误信息里用到）
}
