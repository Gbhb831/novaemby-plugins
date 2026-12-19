// gbhb-doubansync：豆瓣想看/已看 ↔ NovaEmby 双向同步。
//
// 豆瓣想看 → 目标用户收藏；豆瓣已看 → 标记已看；目标用户在 Emby 看完 → 回写豆瓣已看。
// 匹配优先用条目自带的豆瓣 / IMDb ID，片名+年份兜底；映射永久缓存，增量同步，
// 低频请求，被风控自动暂停。只写收藏/已看状态，不删除任何东西。
package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

//go:embed assets/index.html assets/app.js assets/styles.css
var assets embed.FS

type app struct {
	mu      sync.Mutex // 保护 st、mp 及其文件
	st      *state
	mp      map[string]*mapping
	syncing atomic.Bool
	pending sync.Map // 事件回写去重（内部条目 ID）
	loc     *time.Location

	cacheMu     sync.Mutex
	seasonCache map[string][]item

	dcMu  sync.Mutex
	dc    *doubanClient
	dcKey string
}

func main() {
	a := &app{loc: time.UTC, st: newState(), mp: map[string]*mapping{}, seasonCache: map[string][]item{}}
	sdk.Run(&sdk.Plugin{
		OnInit: func(h *sdk.Host) error {
			if loc, err := time.LoadLocation(h.TimeZone()); err == nil && h.TimeZone() != "" {
				a.loc = loc
			}
			if err := a.load(h.DataDir()); err != nil {
				h.Warn("读取上次状态失败，从空状态开始", "error", err.Error())
			}
			if a.st.BannedUntil > 0 && a.st.BannedUntil < time.Now().Unix() {
				a.mu.Lock()
				a.st.BannedUntil = 0
				_ = a.persist(h)
				a.mu.Unlock()
			}
			h.Info("豆瓣同步已启动", "server", h.Server().Version, "marks", len(a.st.Marks), "mappings", len(a.mp))
			return nil
		},

		OnConfigure: func(h *sdk.Host, cfg sdk.Config) error {
			if u := strings.TrimSpace(cfg.String("hostUrl")); u != "" && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
				return errors.New("宿主地址要以 http:// 或 https:// 开头")
			}
			if strings.TrimSpace(cfg.String("embyUser")) == "" {
				return errors.New("要填同步到哪个账号")
			}
			if raw := strings.TrimSpace(cfg.String("doubanCookie")); raw != "" {
				if _, err := parseDoubanCookie(raw); err != nil {
					return err
				}
			}
			if p := strings.TrimSpace(cfg.String("doubanProxy")); p != "" && !strings.HasPrefix(p, "http://") && !strings.HasPrefix(p, "https://") {
				return errors.New("代理地址要以 http:// 或 https:// 开头")
			}
			return nil
		},

		OnEvent: func(h *sdk.Host, ev sdk.Event) {
			switch ev.Name {
			case "playback.stopped":
				a.onStopped(h, ev)
			case "metadata.item_ready":
				a.onItemReady(h, ev)
			case "metadata.douban_banned":
				a.onDoubanBanned(h)
			}
		},

		Routes: map[string]sdk.HandlerFunc{
			"GET /doubansync":                  a.handlePage,
			"GET /doubansync/":                 a.handlePage,
			"GET /doubansync/app.js":           a.serveAsset("assets/app.js", "application/javascript; charset=utf-8"),
			"GET /doubansync/styles.css":       a.serveAsset("assets/styles.css", "text/css; charset=utf-8"),
			"GET /doubansync/api/status":       a.handleStatus,
			"GET /doubansync/api/diag":         a.handleDiag,
			"POST /doubansync/api/sync":        a.handleSync,
			"POST /doubansync/api/test-cookie": a.handleTestCookie,
			"POST /doubansync/api/match":       a.handleMatch,
			"POST /doubansync/api/ignore":      a.handleIgnore(true),
			"POST /doubansync/api/restore":     a.handleIgnore(false),
			"POST /doubansync/api/remark":      a.handleRemark,
		},

		Tasks: map[string]sdk.TaskFunc{
			"Sync": func(h *sdk.Host, t *sdk.Task) (string, error) {
				return a.taskRun(h, t, false)
			},
			"Full": func(h *sdk.Host, t *sdk.Task) (string, error) {
				return a.taskRun(h, t, true)
			},
		},
	})
}

func (a *app) taskRun(h *sdk.Host, t *sdk.Task, full bool) (string, error) {
	cfg := h.Config()
	if strings.TrimSpace(cfg.String("doubanCookie")) == "" {
		return "", sdk.Skip("还没有填豆瓣 Cookie")
	}
	if strings.TrimSpace(cfg.String("apiKey")) == "" {
		return "", sdk.Skip("还没有填管理员 API 密钥")
	}
	summary, err := a.runSync(t.Context, h, full)
	if err != nil {
		if errors.Is(err, errBanned) {
			return "", sdk.Skip(err.Error())
		}
		return "", err
	}
	t.Progress(100)
	return summary, nil
}

// ───── 豆瓣客户端 ─────

func (a *app) client(h *sdk.Host) (*doubanClient, error) {
	cfg := h.Config()
	ci, err := parseDoubanCookie(cfg.String("doubanCookie"))
	if err != nil {
		return nil, err
	}
	gap := cfg.Int("requestGapSeconds")
	if gap < 2 {
		gap = 4
	}
	proxy := strings.TrimSpace(cfg.String("doubanProxy"))
	key := ci.Header + "|" + strconv.FormatInt(gap, 10) + "|" + proxy
	a.dcMu.Lock()
	defer a.dcMu.Unlock()
	if a.dc == nil || a.dcKey != key {
		a.dc = newDoubanClient(ci, time.Duration(gap)*time.Second, proxy, func(reason string) { a.onBan(h, reason) })
		a.dcKey = key
	}
	a.mu.Lock()
	bu := a.st.BannedUntil
	a.mu.Unlock()
	a.dc.setBannedUntil(bu)
	return a.dc, nil
}

func (a *app) currentClient() *doubanClient {
	a.dcMu.Lock()
	defer a.dcMu.Unlock()
	return a.dc
}

// onBan 风控熔断：记状态 + 活动记录告警。
func (a *app) onBan(h *sdk.Host, reason string) {
	until := time.Now().Add(banCooldown).Unix()
	a.mu.Lock()
	if until > a.st.BannedUntil {
		a.st.BannedUntil = until
	}
	a.st.LastError = "豆瓣风控：" + reason
	a.addLog("error", "豆瓣风控（"+reason+"），同步暂停 6 小时")
	_ = a.persist(h)
	a.mu.Unlock()
	_ = h.Activity(context.Background(), "豆瓣同步", "豆瓣风控（"+reason+"），同步暂停 6 小时，请降低频率或稍后再试", "error")
}

// seasonItemID 带缓存的季查找。
func (a *app) seasonItemID(ctx context.Context, hc *hostClient, userID, seriesID string, n int) string {
	a.cacheMu.Lock()
	ss, ok := a.seasonCache[seriesID]
	a.cacheMu.Unlock()
	if !ok {
		var err error
		ss, err = hc.seasons(ctx, userID, seriesID)
		if err != nil {
			return ""
		}
		a.cacheMu.Lock()
		a.seasonCache[seriesID] = ss
		a.cacheMu.Unlock()
	}
	for _, s := range ss {
		if s.IndexNumber != nil && *s.IndexNumber == n {
			return s.ID
		}
	}
	return ""
}

// ───── HTTP ─────

func requireAdmin(r *sdk.Request) *sdk.Response {
	if r.User == nil {
		return sdk.JSON(http.StatusUnauthorized, map[string]string{"error": "需要登录"})
	}
	if !r.User.IsAdmin {
		return sdk.JSON(http.StatusForbidden, map[string]string{"error": "需要管理员"})
	}
	return nil
}

func (a *app) handlePage(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if resp := requireAdmin(r); resp != nil {
		return resp
	}
	b, err := assets.ReadFile("assets/index.html")
	if err != nil {
		return sdk.Text(http.StatusInternalServerError, err.Error())
	}
	return sdk.Bytes(http.StatusOK, "text/html; charset=utf-8", b)
}

func (a *app) serveAsset(name, contentType string) sdk.HandlerFunc {
	return func(h *sdk.Host, r *sdk.Request) *sdk.Response {
		if resp := requireAdmin(r); resp != nil {
			return resp
		}
		b, err := assets.ReadFile(name)
		if err != nil {
			return sdk.Text(http.StatusNotFound, "not found")
		}
		return sdk.Bytes(http.StatusOK, contentType, b)
	}
}

// handleStatus 页面轮询的状态。
func (a *app) handleStatus(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if resp := requireAdmin(r); resp != nil {
		return resp
	}
	cfg := h.Config()
	_, cookieErr := parseDoubanCookie(cfg.String("doubanCookie"))
	a.mu.Lock()
	wish, done, unmatched := a.counts()
	var un []map[string]any
	for id, m := range a.st.Marks {
		if m.ItemID == "" && !a.st.Ignored[id] {
			un = append(un, map[string]any{"doubanId": id, "title": m.Title, "year": m.Year, "status": m.Status})
		}
	}
	var ig []map[string]any
	for id := range a.st.Ignored {
		if m := a.st.Marks[id]; m != nil {
			ig = append(ig, map[string]any{"doubanId": id, "title": m.Title, "year": m.Year, "status": m.Status})
		}
	}
	logs := a.st.Log
	if len(logs) > 20 {
		logs = logs[len(logs)-20:]
	}
	st := map[string]any{
		"uid": a.st.UID, "userId": a.st.UserID, "userName": a.st.UserName,
		"lastSyncAt": a.st.LastSyncAt, "lastFullAt": a.st.LastFullAt, "lastError": a.st.LastError,
		"bannedUntil": a.st.BannedUntil, "wish": wish, "done": done, "unmatched": unmatched,
		"favOps": a.st.FavOps, "playedOps": a.st.PlayedOps, "reversePushed": a.st.ReversePushed,
		"reverseBaselined": a.st.ReverseBaselined, "forwardComplete": a.st.ForwardComplete, "mappings": len(a.mp),
		"unfavOps": a.st.UnfavOps, "unwishOps": a.st.UnwishOps, "favBaseline": a.st.FavBaseline != nil,
	}
	a.mu.Unlock()
	return sdk.JSON(http.StatusOK, map[string]any{
		"syncing": a.syncing.Load(),
		"configured": map[string]bool{
			"cookie":  cookieErr == nil,
			"apiKey":  strings.TrimSpace(cfg.String("apiKey")) != "",
			"hostUrl": strings.TrimSpace(cfg.String("hostUrl")) != "",
		},
		"cookieError":   errString(cookieErr),
		"embyUser":      cfg.String("embyUser"),
		"reverseSync":   cfg.Bool("reverseSync"),
		"unlinkWish":    cfg.Bool("unlinkWish"),
		"timeZone":      a.loc.String(),
		"state":         st,
		"unmatchedList": un,
		"ignoredList":   ig,
		"log":           logs,
	})
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// handleDiag 诊断：marks 状态分布。
func (a *app) handleDiag(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if resp := requireAdmin(r); resp != nil {
		return resp
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	dist := map[string]int{}
	for _, m := range a.st.Marks {
		dist[m.Status]++
	}
	return sdk.JSON(http.StatusOK, map[string]any{"total": len(a.st.Marks), "byStatus": dist, "mappings": len(a.mp)})
}

// handleSync 手动触发同步（后台跑，页面轮询状态）。
func (a *app) handleSync(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if resp := requireAdmin(r); resp != nil {
		return resp
	}
	var body struct {
		Mode string `json:"mode"`
	}
	_ = json.Unmarshal(r.Body, &body)
	full := body.Mode == "full"
	if a.syncing.Load() {
		return sdk.JSON(http.StatusConflict, map[string]string{"error": "上一次同步还在进行"})
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		if _, err := a.runSync(ctx, h, full); err != nil {
			h.Warn("手动同步失败", "error", err.Error())
		}
	}()
	return sdk.JSON(http.StatusAccepted, map[string]any{"started": true, "full": full})
}

// handleTestCookie 验证 Cookie：拉一页混合列表，返回 uid 和想看/已看计数。
func (a *app) handleTestCookie(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if resp := requireAdmin(r); resp != nil {
		return resp
	}
	dc, err := a.client(h)
	if err != nil {
		return sdk.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	wish, done, err := dc.countInterests(r.Context)
	if err != nil {
		return sdk.JSON(http.StatusBadGateway, map[string]string{"error": "读豆瓣列表失败：" + err.Error()})
	}
	a.mu.Lock()
	a.st.UID = dc.ci.UID
	a.addLog("info", fmt.Sprintf("Cookie 有效：豆瓣 UID %s，想看 %d / 已看 %d", dc.ci.UID, wish, done))
	_ = a.persist(h)
	a.mu.Unlock()
	return sdk.JSON(http.StatusOK, map[string]any{"uid": dc.ci.UID, "wishTotal": wish, "doneTotal": done})
}

// handleMatch 人工指定匹配：doubanId + Emby 条目 ID 或 IMDb 号。
func (a *app) handleMatch(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if resp := requireAdmin(r); resp != nil {
		return resp
	}
	var body struct {
		DoubanID string `json:"doubanId"`
		Query    string `json:"query"`
	}
	if err := json.Unmarshal(r.Body, &body); err != nil || body.DoubanID == "" || strings.TrimSpace(body.Query) == "" {
		return sdk.JSON(http.StatusBadRequest, map[string]string{"error": "要提供 doubanId 和 query（Emby 条目 ID 或 IMDb 号）"})
	}
	cfg := h.Config()
	hc := newHostClient(cfg.String("hostUrl"), cfg.String("apiKey"))
	q := strings.TrimSpace(body.Query)
	var it *item
	var err error
	if strings.HasPrefix(strings.ToLower(q), "tt") {
		it, err = hc.findByProvider(r.Context, "imdb", q)
	} else {
		it, err = hc.itemByID(r.Context, q)
		if err != nil {
			it, err = hc.findByProvider(r.Context, "tmdb", q)
		}
	}
	if err != nil {
		return sdk.JSON(http.StatusBadGateway, map[string]string{"error": err.Error()})
	}
	if it == nil {
		return sdk.JSON(http.StatusNotFound, map[string]string{"error": "库里找不到这个条目"})
	}
	seriesID, season := it.ID, 0
	if strings.EqualFold(it.Type, "Season") {
		seriesID = it.SeriesID
		if it.IndexNumber != nil {
			season = *it.IndexNumber
		}
	}
	a.mu.Lock()
	m := a.st.Marks[body.DoubanID]
	if m == nil {
		m = &markRec{Status: "wish", Title: it.Name}
		a.st.Marks[body.DoubanID] = m
	}
	mp := a.mp[body.DoubanID]
	if mp == nil {
		mp = &mapping{Title: m.Title, Year: m.Year}
		a.mp[body.DoubanID] = mp
	}
	mp.ItemID, mp.Season, mp.Manual, mp.At = seriesID, season, true, time.Now().Unix()
	m.ItemID, m.Season = seriesID, season
	delete(a.st.Ignored, body.DoubanID)
	status, createTime, title, year := m.Status, m.CreateTime, m.Title, m.Year
	uid := a.st.UserID
	a.mu.Unlock()
	if uid == "" {
		u, err := hc.resolveUser(r.Context, cfg.String("embyUser"))
		if err != nil {
			return sdk.JSON(http.StatusBadGateway, map[string]string{"error": err.Error()})
		}
		uid = u.ID
	}
	in := interest{Status: status, CreateTime: createTime, Subject: subject{ID: flexString(body.DoubanID), Title: title, Year: flexString(year)}}
	if err := a.applyMark(r.Context, h, hc, uid, body.DoubanID, in, matchResult{ItemID: seriesID, Season: season}); err != nil {
		return sdk.JSON(http.StatusBadGateway, map[string]string{"error": err.Error()})
	}
	a.mu.Lock()
	a.addLog("info", fmt.Sprintf("人工匹配：豆瓣 %s → 《%s》", body.DoubanID, it.Name))
	_ = a.persist(h)
	a.mu.Unlock()
	return sdk.JSON(http.StatusOK, map[string]any{"ok": true, "item": it.Name})
}

// handleRemark 重新标豆瓣想看（测试/恢复用）：{doubanId, kind: movie|tv}。
func (a *app) handleRemark(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if resp := requireAdmin(r); resp != nil {
		return resp
	}
	var body struct {
		DoubanID string `json:"doubanId"`
		Kind     string `json:"kind"`
	}
	if err := json.Unmarshal(r.Body, &body); err != nil || body.DoubanID == "" {
		return sdk.JSON(http.StatusBadRequest, map[string]string{"error": "要提供 doubanId"})
	}
	dc, err := a.client(h)
	if err != nil {
		return sdk.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	kind := body.Kind
	if kind != "tv" {
		kind = "movie"
	}
	if err := dc.markStatusKind(r.Context, kind, body.DoubanID, "wish"); err != nil {
		return sdk.JSON(http.StatusBadGateway, map[string]string{"error": err.Error()})
	}
	return sdk.JSON(http.StatusOK, map[string]any{"ok": true})
}

// handleIgnore 忽略 / 恢复一个未匹配条目。
func (a *app) handleIgnore(ignore bool) sdk.HandlerFunc {
	return func(h *sdk.Host, r *sdk.Request) *sdk.Response {
		if resp := requireAdmin(r); resp != nil {
			return resp
		}
		var body struct {
			DoubanID string `json:"doubanId"`
		}
		if err := json.Unmarshal(r.Body, &body); err != nil || body.DoubanID == "" {
			return sdk.JSON(http.StatusBadRequest, map[string]string{"error": "要提供 doubanId"})
		}
		a.mu.Lock()
		if ignore {
			a.st.Ignored[body.DoubanID] = true
		} else {
			delete(a.st.Ignored, body.DoubanID)
		}
		_ = a.persist(h)
		a.mu.Unlock()
		return sdk.JSON(http.StatusOK, map[string]any{"ok": true})
	}
}
