// gbhb-playstats：NovaEmby 播放统计看板。
//
// 订阅播放事件，把每次播放合并成一条会话记录（实际观看时长、是否看完），
// 提供按用户 / 设备 / 内容 / 日期 / 时段的聚合统计接口和一个内嵌网页看板。
package main

import (
	"context"
	"embed"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

//go:embed assets/index.html assets/app.js assets/styles.css
var assets embed.FS

const ticksPerSecond = 10_000_000

// settings 插件配置（从 manifest 的 config 读入）。
type settings struct {
	retentionDays     int
	maxRecords        int
	completionPercent int
	useProgress       bool
	minWatchSeconds   int
	recordOther       bool
}

func settingsFrom(c sdk.Config) settings {
	s := settings{retentionDays: 365, maxRecords: 50000, completionPercent: 90, useProgress: true, minWatchSeconds: 30}
	if v := int(c.Int("retentionDays")); v > 0 {
		s.retentionDays = v
	}
	if v := int(c.Int("maxRecords")); v > 0 {
		s.maxRecords = v
	}
	if v := int(c.Int("completionPercent")); v > 0 {
		s.completionPercent = v
	}
	if v := int(c.Int("minWatchSeconds")); v >= 0 {
		s.minWatchSeconds = v
	}
	if _, ok := c["useProgress"]; ok {
		s.useProgress = c.Bool("useProgress")
	}
	if _, ok := c["recordOther"]; ok {
		s.recordOther = c.Bool("recordOther")
	}
	return s
}

func validateConfig(c sdk.Config) error {
	for _, r := range []struct {
		key       string
		low, high int
	}{{"retentionDays", 0, 3650}, {"maxRecords", 1000, 500000}, {"completionPercent", 50, 100}, {"minWatchSeconds", 0, 86400}} {
		raw, ok := c[r.key]
		if !ok {
			continue
		}
		switch raw.(type) {
		case float64, int, int64:
		default:
			return fmt.Errorf("%s 必须是整数", r.key)
		}
		if n := int(c.Int(r.key)); n < r.low || n > r.high {
			return fmt.Errorf("%s 超出范围（%d–%d）", r.key, r.low, r.high)
		}
	}
	return nil
}

// active 正在播放的会话（内存里，收到停止事件时落盘）。
type active struct {
	s        *Session
	lastPos  int64
	lastAt   time.Time
	paused   bool
	enriched bool
}

type app struct {
	store *Store
	loc   *time.Location

	cfg   atomic.Pointer[settings]
	mu    sync.Mutex
	live  map[string]*active
	flush atomic.Int64 // 已丢弃的短会话数（仅用于日志）

	// 统计缓存：同一份数据、同一时间范围只算一次
	cacheMu  sync.Mutex
	cacheGen uint64
	cacheKey string
	cacheVal any
}

// playbackEvent 播放事件的字段（只声明用到的；字段名与教程第 6 节一致）。
type playbackEvent struct {
	Session struct {
		UserID        string `json:"UserID"`
		UserName      string `json:"UserName"`
		DeviceName    string `json:"DeviceName"`
		Client        string `json:"Client"`
		ItemID        string `json:"ItemID"`
		PlaySessionID string `json:"PlaySessionID"`
		PositionTicks int64  `json:"PositionTicks"`
		RuntimeTicks  int64  `json:"RuntimeTicks"`
		IsPaused      bool   `json:"IsPaused"`
		Bitrate       int64  `json:"Bitrate"`
		Container     string `json:"Container"`
	} `json:"Session"`
	ItemType           string `json:"ItemType"`
	ItemName           string `json:"ItemName"`
	PlayedToCompletion bool   `json:"PlayedToCompletion"`
	TimedOut           bool   `json:"TimedOut"`
}

func sessionKey(e *playbackEvent, now time.Time) string {
	if e.Session.PlaySessionID != "" {
		return e.Session.PlaySessionID
	}
	return fmt.Sprintf("%s|%s|%d", e.Session.UserID, e.Session.ItemID, now.Unix())
}

func main() {
	a := &app{live: map[string]*active{}}
	sdk.Run(&sdk.Plugin{
		OnInit: func(h *sdk.Host) error {
			if err := validateConfig(h.Config()); err != nil {
				return err
			}
			cfg := settingsFrom(h.Config())
			a.cfg.Store(&cfg)
			loc, err := time.LoadLocation(h.TimeZone())
			if err != nil || h.TimeZone() == "" {
				h.Warn("宿主没有提供有效时区，统计按 UTC 计算", "timeZone", h.TimeZone())
				loc = time.UTC
			}
			a.loc = loc
			store, err := OpenStore(filepath.Join(h.DataDir(), "sessions.jsonl"))
			if err != nil {
				return fmt.Errorf("打开数据文件失败：%w", err)
			}
			a.store = store
			if n := store.BadLines(); n > 0 {
				h.Warn("数据文件里有损坏的记录行，已跳过", "lines", n)
			}
			h.Info("播放统计看板已启动", "records", store.Len(), "timeZone", loc.String(), "server", h.Server().Version)
			return nil
		},

		OnConfigure: func(h *sdk.Host, cfg sdk.Config) error {
			if err := validateConfig(cfg); err != nil {
				return err
			}
			s := settingsFrom(cfg)
			a.cfg.Store(&s)
			h.Info("配置已更新", "retentionDays", s.retentionDays, "maxRecords", s.maxRecords)
			return nil
		},

		OnEvent: func(h *sdk.Host, ev sdk.Event) { a.onEvent(h, ev) },

		Routes: map[string]sdk.HandlerFunc{
			"GET /playstats":              a.handlePage,
			"GET /playstats/":             a.handlePage,
			"GET /playstats/app.js":       a.serveAsset("assets/app.js", "application/javascript; charset=utf-8"),
			"GET /playstats/styles.css":   a.serveAsset("assets/styles.css", "text/css; charset=utf-8"),
			"GET /playstats/api/summary":  a.handleSummary,
			"GET /playstats/api/users":    a.handleUsers,
			"GET /playstats/api/devices":  a.handleDevices,
			"GET /playstats/api/items":    a.handleItems,
			"GET /playstats/api/daily":    a.handleDaily,
			"GET /playstats/api/heatmap":  a.handleHeatmap,
			"GET /playstats/api/sessions": a.handleSessions,
			"GET /playstats/api/export":   a.handleExport,
			"POST /playstats/api/clear":   a.handleClear,
		},

		Tasks: map[string]sdk.TaskFunc{
			"Cleanup": a.taskCleanup,
			"Report":  a.taskReport,
		},

		OnShutdown: func(h *sdk.Host) {
			n := a.flushActive()
			h.Info("播放统计看板停止", "flushedActive", n, "records", a.store.Len())
		},
	})
}

// ───── 事件 ─────

func (a *app) onEvent(h *sdk.Host, ev sdk.Event) {
	switch ev.Name {
	case "playback.started", "playback.progress", "playback.paused", "playback.stopped":
	default:
		return
	}
	var e playbackEvent
	if ev.Decode(&e) != nil || e.Session.ItemID == "" {
		return
	}
	now := time.Now()
	cfg := *a.cfg.Load()
	if !cfg.recordOther && !isCountedType(e.ItemType) {
		return
	}
	id := sessionKey(&e, now)

	a.mu.Lock()
	ac := a.live[id]
	switch ev.Name {
	case "playback.started":
		if ac == nil {
			ac = &active{s: &Session{
				ID: id, UserID: e.Session.UserID, UserName: e.Session.UserName,
				Client: e.Session.Client, DeviceName: e.Session.DeviceName,
				ItemID: e.Session.ItemID, ItemName: e.ItemName, ItemType: e.ItemType,
				StartedAt: now.Unix(), RuntimeTicks: e.Session.RuntimeTicks,
				Bitrate: e.Session.Bitrate, Container: e.Session.Container,
			}, lastPos: e.Session.PositionTicks, lastAt: now}
			a.live[id] = ac
			go a.enrich(h, id, e.Session.ItemID)
		}
		ac.advance(e.Session.PositionTicks, now, cfg.useProgress)
	case "playback.progress", "playback.paused":
		if ac == nil {
			a.mu.Unlock()
			return // 没有对应开始的进度不新建记录
		}
		ac.advance(e.Session.PositionTicks, now, cfg.useProgress)
		if ev.Name == "playback.paused" {
			ac.paused = e.Session.IsPaused
			ac.lastAt = now
		}
		if e.Session.RuntimeTicks > 0 {
			ac.s.RuntimeTicks = e.Session.RuntimeTicks
		}
	case "playback.stopped":
		if ac == nil {
			a.mu.Unlock()
			return
		}
		delete(a.live, id)
		pos := e.Session.PositionTicks
		runtime := ac.s.RuntimeTicks
		if e.Session.RuntimeTicks > 0 {
			runtime = e.Session.RuntimeTicks
		}
		if pos <= 0 && e.PlayedToCompletion && runtime > 0 {
			pos = runtime
		}
		ac.advance(pos, now, cfg.useProgress)
		s := ac.s
		s.EndedAt = now.Unix()
		s.PositionTicks = pos
		s.RuntimeTicks = runtime
		s.Completed = e.PlayedToCompletion || (runtime > 0 && pos*100/runtime >= int64(cfg.completionPercent))
		if e.Session.Bitrate > 0 {
			s.Bitrate = e.Session.Bitrate
		}
		if e.Session.Container != "" {
			s.Container = e.Session.Container
		}
		if s.WatchedSeconds() < int64(cfg.minWatchSeconds) {
			a.flush.Add(1)
			a.mu.Unlock()
			return
		}
		a.mu.Unlock()
		if err := a.store.Append(s); err != nil && h != nil {
			h.Error("保存播放记录失败", "error", err.Error())
		}
		return
	}
	a.mu.Unlock()
}

// advance 累计实际观看时长：进度前进的部分才算，后退（拖回去）不算，并按真实经过时间封顶，避免拖动进度条虚增。
func (ac *active) advance(pos int64, now time.Time, useProgress bool) {
	if !ac.paused {
		if useProgress {
			if pos > ac.lastPos {
				delta := pos - ac.lastPos
				wall := now.Sub(ac.lastAt)
				limit := int64(wall.Seconds()*1.25*ticksPerSecond) + 2*ticksPerSecond
				if delta > limit {
					delta = limit
				}
				if delta > 0 {
					ac.s.WatchedTicks += delta
				}
			}
		} else if d := now.Sub(ac.lastAt); d > 0 {
			ac.s.WatchedTicks += int64(d.Seconds() * ticksPerSecond)
		}
	}
	if pos > 0 {
		ac.lastPos = pos
	}
	ac.lastAt = now
}

func isCountedType(t string) bool {
	switch strings.ToLower(t) {
	case "movie", "episode":
		return true
	}
	return false
}

// enrich 用 host.item 补上剧名、季集号和媒体库（只读）。h 为 nil 时跳过（仅测试用）。
func (a *app) enrich(h *sdk.Host, id, itemID string) {
	if h == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	it, err := h.Item(ctx, itemID)
	if err != nil {
		if !errors.Is(err, sdk.ErrNotFound) {
			h.Debug("读取条目信息失败", "item", itemID, "error", err.Error())
		}
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	ac := a.live[id]
	if ac == nil || ac.enriched {
		return
	}
	ac.enriched = true
	s := ac.s
	if it.SeriesID != "" {
		s.SeriesID = it.SeriesID
	}
	if it.SeriesName != "" {
		s.SeriesName = it.SeriesName
	}
	if it.SeasonNumber != nil {
		s.SeasonNumber = it.SeasonNumber
	}
	if it.EpisodeNumber != nil {
		s.EpisodeNumber = it.EpisodeNumber
	}
	if it.LibraryID != "" {
		s.LibraryID = it.LibraryID
	}
	if it.RuntimeTicks > 0 {
		s.RuntimeTicks = it.RuntimeTicks
	}
	if s.ItemName == "" {
		s.ItemName = it.Name
	}
	if s.ItemType == "" {
		s.ItemType = it.Type
	}
}

// flushActive 把还在播放的会话存成「不完整」记录（插件停止时调用）。
func (a *app) flushActive() int {
	cfg := *a.cfg.Load()
	a.mu.Lock()
	list := make([]*Session, 0, len(a.live))
	for id, ac := range a.live {
		ac.advance(ac.lastPos, time.Now(), cfg.useProgress)
		ac.s.EndedAt = time.Now().Unix()
		ac.s.PositionTicks = ac.lastPos
		ac.s.Incomplete = true
		list = append(list, ac.s)
		delete(a.live, id)
	}
	a.mu.Unlock()
	n := 0
	for _, s := range list {
		if s.WatchedSeconds() < int64(cfg.minWatchSeconds) {
			continue
		}
		if err := a.store.Append(s); err == nil {
			n++
		}
	}
	return n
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

func queryInt(r *sdk.Request, key string, def, low, high int) int {
	v := strings.TrimSpace(r.Query.Get(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	if n < low {
		return low
	}
	if n > high {
		return high
	}
	return n
}

// scoped 取最近 days 天的记录（带缓存）。
func (a *app) scoped(days int) []*Session {
	all, gen := a.store.Snapshot()
	key := strconv.Itoa(days) + "|" + a.loc.String() + "|" + strconv.FormatInt(time.Now().Unix()/60, 10)
	a.cacheMu.Lock()
	defer a.cacheMu.Unlock()
	if a.cacheGen == gen && a.cacheKey == key {
		if ss, ok := a.cacheVal.([]*Session); ok {
			return ss
		}
	}
	ss := filterSince(all, days, time.Now())
	a.cacheGen, a.cacheKey, a.cacheVal = gen, key, ss
	return ss
}

func (a *app) activeCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.live)
}

func (a *app) handleSummary(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if resp := requireAdmin(r); resp != nil {
		return resp
	}
	days := queryInt(r, "days", 30, 0, 3650)
	ss := a.scoped(days)
	return sdk.JSON(http.StatusOK, buildSummary(ss, days, a.activeCount(), a.store.Len(), a.loc, time.Now()))
}

func (a *app) handleUsers(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if resp := requireAdmin(r); resp != nil {
		return resp
	}
	days := queryInt(r, "days", 30, 0, 3650)
	return sdk.JSON(http.StatusOK, map[string]any{"days": days, "items": byUser(a.scoped(days))})
}

func (a *app) handleDevices(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if resp := requireAdmin(r); resp != nil {
		return resp
	}
	days := queryInt(r, "days", 30, 0, 3650)
	return sdk.JSON(http.StatusOK, map[string]any{"days": days, "items": byDevice(a.scoped(days))})
}

func (a *app) handleItems(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if resp := requireAdmin(r); resp != nil {
		return resp
	}
	days := queryInt(r, "days", 30, 0, 3650)
	limit := queryInt(r, "limit", 20, 1, 200)
	return sdk.JSON(http.StatusOK, map[string]any{"days": days, "items": byItem(a.scoped(days), limit)})
}

func (a *app) handleDaily(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if resp := requireAdmin(r); resp != nil {
		return resp
	}
	days := queryInt(r, "days", 30, 1, 365)
	return sdk.JSON(http.StatusOK, map[string]any{"days": days, "items": byDay(a.scoped(days), days, a.loc, time.Now())})
}

func (a *app) handleHeatmap(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if resp := requireAdmin(r); resp != nil {
		return resp
	}
	days := queryInt(r, "days", 30, 0, 3650)
	return sdk.JSON(http.StatusOK, heatmap(a.scoped(days), a.loc))
}

// sessionRow 给前端的会话明细。
type sessionRow struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	Type           string `json:"type"`
	UserName       string `json:"userName"`
	Client         string `json:"client"`
	DeviceName     string `json:"deviceName"`
	StartedAt      int64  `json:"startedAt"`
	EndedAt        int64  `json:"endedAt"`
	WatchedSeconds int64  `json:"watchedSeconds"`
	Completed      bool   `json:"completed"`
	Incomplete     bool   `json:"incomplete"`
	Bitrate        int64  `json:"bitrate"`
	Container      string `json:"container"`
}

func toRows(ss []*Session) []sessionRow {
	out := make([]sessionRow, 0, len(ss))
	for _, s := range ss {
		out = append(out, sessionRow{ID: s.ID, Title: s.Title(), Type: s.ItemType, UserName: s.UserName,
			Client: s.Client, DeviceName: s.DeviceName, StartedAt: s.StartedAt, EndedAt: s.EndedAt,
			WatchedSeconds: s.WatchedSeconds(), Completed: s.Completed, Incomplete: s.Incomplete,
			Bitrate: s.Bitrate, Container: s.Container})
	}
	return out
}

func (a *app) handleSessions(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if resp := requireAdmin(r); resp != nil {
		return resp
	}
	days := queryInt(r, "days", 30, 0, 3650)
	limit := queryInt(r, "limit", 50, 1, 500)
	offset := queryInt(r, "offset", 0, 0, 1_000_000)
	ss := a.scoped(days)
	rows := toRows(ss)
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].StartedAt > rows[j].StartedAt })
	total := len(rows)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return sdk.JSON(http.StatusOK, map[string]any{"days": days, "total": total, "offset": offset, "items": rows[offset:end]})
}

func (a *app) handleExport(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if resp := requireAdmin(r); resp != nil {
		return resp
	}
	days := queryInt(r, "days", 30, 0, 3650)
	ss := a.scoped(days)
	var b strings.Builder
	b.WriteString("\ufeff") // Excel 打开中文不乱码
	w := csv.NewWriter(&b)
	_ = w.Write([]string{"开始时间", "结束时间", "用户", "客户端", "设备", "内容", "类型", "观看秒数", "看完", "不完整", "码率", "容器"})
	loc := a.loc
	for _, s := range ss {
		_ = w.Write([]string{
			s.StartedAtTime(loc).Format("2006-01-02 15:04:05"),
			time.Unix(s.EndedAt, 0).In(loc).Format("2006-01-02 15:04:05"),
			s.UserName, s.Client, s.DeviceName, s.Title(), s.ItemType,
			strconv.FormatInt(s.WatchedSeconds(), 10), strconv.FormatBool(s.Completed), strconv.FormatBool(s.Incomplete),
			strconv.FormatInt(s.Bitrate, 10), s.Container,
		})
	}
	w.Flush()
	resp := sdk.Bytes(http.StatusOK, "text/csv; charset=utf-8", []byte(b.String()))
	resp.Header.Set("Content-Disposition", `attachment; filename="playstats.csv"`)
	return resp
}

func (a *app) handleClear(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if resp := requireAdmin(r); resp != nil {
		return resp
	}
	n := a.store.Len()
	if err := a.store.Replace(nil); err != nil {
		return sdk.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	h.Info("管理员清空了播放统计", "removed", n)
	return sdk.JSON(http.StatusOK, map[string]any{"removed": n})
}

// ───── 计划任务 ─────

func (a *app) taskCleanup(h *sdk.Host, t *sdk.Task) (string, error) {
	cfg := *a.cfg.Load()
	all, _ := a.store.Snapshot()
	keep := all
	if cfg.retentionDays > 0 {
		cut := time.Now().AddDate(0, 0, -cfg.retentionDays).Unix()
		keep = keep[:0]
		for _, s := range all {
			if s.StartedAt >= cut {
				keep = append(keep, s)
			}
		}
	}
	if len(keep) > cfg.maxRecords {
		keep = keep[len(keep)-cfg.maxRecords:]
	}
	removed := len(all) - len(keep)
	if removed == 0 {
		return "", sdk.Skip("没有需要清理的记录")
	}
	if err := a.store.Replace(keep); err != nil {
		return "", err
	}
	return fmt.Sprintf("清理了 %d 条记录，保留 %d 条", removed, len(keep)), nil
}

func (a *app) taskReport(h *sdk.Host, t *sdk.Task) (string, error) {
	all, _ := a.store.Snapshot()
	ss := filterSince(all, 1, time.Now())
	if len(ss) == 0 {
		return "", sdk.Skip("最近 24 小时没有播放记录")
	}
	sum := buildSummary(ss, 1, a.activeCount(), len(all), a.loc, time.Now())
	msg := fmt.Sprintf("最近 24 小时：%d 次播放，%d 位用户，累计观看 %s，看完 %d 次",
		sum.Sessions, sum.Users, humanDuration(sum.WatchedSeconds), sum.Completed)
	if err := h.Activity(t.Context, "播放统计日报", msg, "info"); err != nil {
		return msg, nil
	}
	return msg, nil
}

func humanDuration(sec int64) string {
	h, m := sec/3600, (sec%3600)/60
	if h > 0 {
		return fmt.Sprintf("%d 小时 %d 分", h, m)
	}
	return fmt.Sprintf("%d 分", m)
}
