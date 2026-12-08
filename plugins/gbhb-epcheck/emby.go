// 通过宿主的 Emby 兼容接口读取媒体库条目（只读）。
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// hostClient 访问宿主接口的最小客户端。不走代理（宿主接口在本机）。
type hostClient struct {
	base string
	key  string
	hc   *http.Client
}

func newHostClient(base, key string) *hostClient {
	return &hostClient{
		base: strings.TrimRight(strings.TrimSpace(base), "/"),
		key:  strings.TrimSpace(key),
		hc:   &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{Proxy: nil}},
	}
}

func (c *hostClient) get(ctx context.Context, path string, q url.Values, out any) error {
	if c.base == "" {
		return fmt.Errorf("没有配置宿主地址")
	}
	if c.key == "" {
		return fmt.Errorf("没有配置管理员 API 密钥")
	}
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Emby-Token", c.key)
	req.Header.Set("Accept", "application/json")
	res, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("访问宿主接口失败：%w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return fmt.Errorf("宿主接口返回 %d：API 密钥无效或不是管理员", res.StatusCode)
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("宿主接口 %s 返回 %d", path, res.StatusCode)
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(res.Body).Decode(out); err != nil {
		return fmt.Errorf("解析宿主接口 %s 的返回失败：%w", path, err)
	}
	return nil
}

// library 媒体库。
type library struct {
	ID             string `json:"ItemId"`
	Name           string `json:"Name"`
	CollectionType string `json:"CollectionType"`
}

// item 宿主条目（只取判定需要的字段）。
type item struct {
	ID                string            `json:"Id"`
	Name              string            `json:"Name"`
	SeriesID          string            `json:"SeriesId"`
	SeriesName        string            `json:"SeriesName"`
	ParentIndexNumber *int              `json:"ParentIndexNumber"`
	IndexNumber       *int              `json:"IndexNumber"`
	ProviderIDs       map[string]string `json:"ProviderIds"`
	Path              string            `json:"Path"`
	ProductionYear    int               `json:"ProductionYear"`
	MediaSources      []struct {
		ID string `json:"Id"`
	} `json:"MediaSources"` // 一个条目可能有多个版本（媒体源）
}

type itemsPage struct {
	Items            []item `json:"Items"`
	TotalRecordCount int    `json:"TotalRecordCount"`
}

// tvLibraries 剧集类媒体库。
func (c *hostClient) tvLibraries(ctx context.Context) ([]library, error) {
	var all []library
	if err := c.get(ctx, "/emby/Library/VirtualFolders", nil, &all); err != nil {
		return nil, err
	}
	out := make([]library, 0, len(all))
	for _, l := range all {
		if strings.EqualFold(l.CollectionType, "tvshows") && l.ID != "" {
			out = append(out, l)
		}
	}
	return out, nil
}

// items 分页读取某个库下的条目。
func (c *hostClient) items(ctx context.Context, parentID, itemType, fields string) ([]item, error) {
	const pageSize = 500
	var out []item
	for start := 0; ; start += pageSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		q := url.Values{}
		q.Set("ParentId", parentID)
		q.Set("Recursive", "true")
		q.Set("IncludeItemTypes", itemType)
		q.Set("Fields", fields)
		q.Set("StartIndex", fmt.Sprint(start))
		q.Set("Limit", fmt.Sprint(pageSize))
		var page itemsPage
		if err := c.get(ctx, "/emby/Items", q, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if len(page.Items) < pageSize || (page.TotalRecordCount > 0 && len(out) >= page.TotalRecordCount) {
			break
		}
		if len(page.Items) == 0 {
			break
		}
	}
	return out, nil
}

func (c *hostClient) series(ctx context.Context, libID string) ([]item, error) {
	return c.items(ctx, libID, "Series", "ProviderIds,Path,ProductionYear")
}

func (c *hostClient) episodes(ctx context.Context, libID string) ([]item, error) {
	return c.items(ctx, libID, "Episode", "ProviderIds,SeriesId,ParentIndexNumber,IndexNumber,Path,MediaSources")
}

// hostEpisodeCount 宿主按条目查询给出的单集总数（不带用户，等同全库）。
// 用它和逐库枚举的结果对账，确认没有漏扫。
func (c *hostClient) hostEpisodeCount(ctx context.Context) (int, error) {
	q := url.Values{}
	q.Set("Recursive", "true")
	q.Set("IncludeItemTypes", "Episode")
	q.Set("Limit", "0")
	var page itemsPage
	if err := c.get(ctx, "/emby/Items", q, &page); err != nil {
		return 0, err
	}
	return page.TotalRecordCount, nil
}
