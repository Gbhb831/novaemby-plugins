// 通过宿主的 Emby 兼容接口读条目、给目标用户写收藏/已看状态。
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

func (c *hostClient) do(ctx context.Context, method, path string, q url.Values, out any) error {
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
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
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
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("宿主接口 %s %s 返回 %d", method, path, res.StatusCode)
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(res.Body).Decode(out); err != nil {
		return fmt.Errorf("解析宿主接口 %s 的返回失败：%w", path, err)
	}
	return nil
}

func (c *hostClient) get(ctx context.Context, path string, q url.Values, out any) error {
	return c.do(ctx, http.MethodGet, path, q, out)
}

// embyUser 宿主账号。
type embyUser struct {
	ID   string `json:"Id"`
	Name string `json:"Name"`
}

func (c *hostClient) users(ctx context.Context) ([]embyUser, error) {
	var out []embyUser
	err := c.get(ctx, "/emby/Users", nil, &out)
	return out, err
}

// resolveUser 按用户名（不区分大小写）或用户 ID 找账号。
func (c *hostClient) resolveUser(ctx context.Context, nameOrID string) (embyUser, error) {
	nameOrID = strings.TrimSpace(nameOrID)
	users, err := c.users(ctx)
	if err != nil {
		return embyUser{}, err
	}
	for _, u := range users {
		if strings.EqualFold(u.Name, nameOrID) || u.ID == nameOrID {
			return u, nil
		}
	}
	return embyUser{}, fmt.Errorf("找不到账号 %q", nameOrID)
}

// item 宿主条目（只取需要的字段）。
type item struct {
	ID             string            `json:"Id"`
	Name           string            `json:"Name"`
	Type           string            `json:"Type"`
	SeriesID       string            `json:"SeriesId"`
	SeriesName     string            `json:"SeriesName"`
	IndexNumber    *int              `json:"IndexNumber"`
	ProviderIDs    map[string]string `json:"ProviderIds"`
	ProductionYear int               `json:"ProductionYear"`
}

func (it item) provider(kind string) string { return it.ProviderIDs[kind] }

type itemsPage struct {
	Items            []item `json:"Items"`
	TotalRecordCount int    `json:"TotalRecordCount"`
}

// mediaItems 全部电影 + 剧集（带外部 ID 和年份），分页读。
func (c *hostClient) mediaItems(ctx context.Context) ([]item, error) {
	const pageSize = 500
	var out []item
	for start := 0; ; start += pageSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		q := url.Values{}
		q.Set("Recursive", "true")
		q.Set("IncludeItemTypes", "Movie,Series")
		q.Set("Fields", "ProviderIds,ProductionYear")
		q.Set("StartIndex", fmt.Sprint(start))
		q.Set("Limit", fmt.Sprint(pageSize))
		var page itemsPage
		if err := c.get(ctx, "/emby/Items", q, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if len(page.Items) < pageSize || len(page.Items) == 0 || (page.TotalRecordCount > 0 && len(out) >= page.TotalRecordCount) {
			break
		}
	}
	return out, nil
}

// playedItems 目标用户已看的电影 + 剧集。
func (c *hostClient) playedItems(ctx context.Context, userID string) ([]item, error) {
	const pageSize = 500
	var out []item
	for start := 0; ; start += pageSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		q := url.Values{}
		q.Set("Recursive", "true")
		q.Set("IncludeItemTypes", "Movie,Series")
		q.Set("Filters", "IsPlayed")
		q.Set("Fields", "ProviderIds,ProductionYear")
		q.Set("StartIndex", fmt.Sprint(start))
		q.Set("Limit", fmt.Sprint(pageSize))
		var page itemsPage
		if err := c.get(ctx, "/emby/Users/"+userID+"/Items", q, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if len(page.Items) < pageSize || len(page.Items) == 0 || (page.TotalRecordCount > 0 && len(out) >= page.TotalRecordCount) {
			break
		}
	}
	return out, nil
}

// itemByID 按 Emby 条目 ID 查条目。
func (c *hostClient) itemByID(ctx context.Context, id string) (*item, error) {
	q := url.Values{}
	q.Set("Ids", id)
	q.Set("Fields", "ProviderIds,ProductionYear")
	var page itemsPage
	if err := c.get(ctx, "/emby/Items", q, &page); err != nil {
		return nil, err
	}
	if len(page.Items) == 0 {
		return nil, fmt.Errorf("条目 %s 不存在", id)
	}
	return &page.Items[0], nil
}

// findByProvider 按外部 ID 查库内条目（kind: tmdb / imdb / douban）。
func (c *hostClient) findByProvider(ctx context.Context, kind, id string) (*item, error) {
	if id == "" {
		return nil, nil
	}
	q := url.Values{}
	q.Set("Recursive", "true")
	q.Set("AnyProviderIdEquals", kind+"."+id)
	q.Set("IncludeItemTypes", "Movie,Series")
	q.Set("Fields", "ProviderIds,ProductionYear")
	q.Set("Limit", "1")
	var page itemsPage
	if err := c.get(ctx, "/emby/Items", q, &page); err != nil {
		return nil, err
	}
	if len(page.Items) == 0 {
		return nil, nil
	}
	return &page.Items[0], nil
}

// seasons 剧集的季列表。
func (c *hostClient) seasons(ctx context.Context, userID, seriesID string) ([]item, error) {
	q := url.Values{}
	q.Set("UserId", userID)
	q.Set("Fields", "ProviderIds")
	var out []item
	err := c.get(ctx, "/emby/Shows/"+seriesID+"/Seasons", q, &out)
	return out, err
}

// markPlayed 标记已看（电影/剧集/季均可；剧集=全剧，季=整季）。
func (c *hostClient) markPlayed(ctx context.Context, userID, itemID string) error {
	return c.do(ctx, http.MethodPost, "/emby/Users/"+userID+"/PlayedItems/"+itemID, nil, nil)
}

// removeFavorite 取消收藏。
func (c *hostClient) removeFavorite(ctx context.Context, userID, itemID string) error {
	return c.do(ctx, http.MethodDelete, "/emby/Users/"+userID+"/FavoriteItems/"+itemID, nil, nil)
}

// favoriteItems 目标用户当前收藏的电影 + 剧集。
func (c *hostClient) favoriteItems(ctx context.Context, userID string) ([]item, error) {
	const pageSize = 500
	var out []item
	for start := 0; ; start += pageSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		q := url.Values{}
		q.Set("Recursive", "true")
		q.Set("IncludeItemTypes", "Movie,Series")
		q.Set("Filters", "IsFavorite")
		q.Set("Fields", "ProviderIds,ProductionYear")
		q.Set("StartIndex", fmt.Sprint(start))
		q.Set("Limit", fmt.Sprint(pageSize))
		var page itemsPage
		if err := c.get(ctx, "/emby/Users/"+userID+"/Items", q, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if len(page.Items) < pageSize || len(page.Items) == 0 || (page.TotalRecordCount > 0 && len(out) >= page.TotalRecordCount) {
			break
		}
	}
	return out, nil
}

// addFavorite 收藏。
func (c *hostClient) addFavorite(ctx context.Context, userID, itemID string) error {
	return c.do(ctx, http.MethodPost, "/emby/Users/"+userID+"/FavoriteItems/"+itemID, nil, nil)
}
