// gbhb-epcheck：NovaEmby 缺集检查（阶段 1：库内断档检测）。
//
// 通过宿主的 Emby 兼容接口枚举剧集库，按季检查集号断档、重复和起始集号异常，
// 结果存到插件数据目录并提供报告页面。全程只读。
package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

//go:embed assets/index.html assets/app.js assets/styles.css
var assets embed.FS

type app struct {
	mu       sync.Mutex // 串行化扫描
	scanning atomic.Bool
	loc      *time.Location

	repMu sync.RWMutex
	rep   *report
}

func main() {
	a := &app{loc: time.UTC}
	sdk.Run(&sdk.Plugin{
		OnInit: func(h *sdk.Host) error {
			if loc, err := time.LoadLocation(h.TimeZone()); err == nil && h.TimeZone() != "" {
				a.loc = loc
			} else {
				h.Warn("宿主没有提供有效时区，报告时间按 UTC 显示", "timeZone", h.TimeZone())
			}
			if err := a.load(h); err != nil {
				h.Warn("读取上次报告失败，将从空报告开始", "error", err.Error())
			}
			h.Info("缺集检查已启动", "server", h.Server().Version, "timeZone", a.loc.String())
			return nil
		},

		OnConfigure: func(h *sdk.Host, cfg sdk.Config) error {
			if u := strings.TrimSpace(cfg.String("hostUrl")); u != "" && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
				return errors.New("宿主地址要以 http:// 或 https:// 开头")
			}
			return nil
		},

		Routes: map[string]sdk.HandlerFunc{
			"GET /epcheck":            a.handlePage,
			"GET /epcheck/":           a.handlePage,
			"GET /epcheck/app.js":     a.serveAsset("assets/app.js", "application/javascript; charset=utf-8"),
			"GET /epcheck/styles.css": a.serveAsset("assets/styles.css", "text/css; charset=utf-8"),
			"GET /epcheck/api/report": a.handleReport,
			"POST /epcheck/api/scan":  a.handleScan,
		},

		Tasks: map[string]sdk.TaskFunc{
			"Scan": a.taskScan,
		},
	})
}

// ───── 报告存取 ─────

func reportPath(h *sdk.Host) string { return filepath.Join(h.DataDir(), "report.json") }

func (a *app) load(h *sdk.Host) error {
	b, err := os.ReadFile(reportPath(h))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var rep report
	if err := json.Unmarshal(b, &rep); err != nil {
		return err
	}
	a.repMu.Lock()
	a.rep = &rep
	a.repMu.Unlock()
	return nil
}

func (a *app) save(h *sdk.Host, rep *report) error {
	b, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	tmp := reportPath(h) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, reportPath(h)); err != nil {
		os.Remove(tmp)
		return err
	}
	a.repMu.Lock()
	a.rep = rep
	a.repMu.Unlock()
	return nil
}

// ───── 扫描 ─────

func (a *app) scan(ctx context.Context, h *sdk.Host, progress func(float64)) (*report, error) {
	if !a.scanning.CompareAndSwap(false, true) {
		return nil, errors.New("上一次扫描还在进行")
	}
	defer a.scanning.Store(false)
	a.mu.Lock()
	defer a.mu.Unlock()

	cfg := h.Config()
	client := newHostClient(cfg.String("hostUrl"), cfg.String("apiKey"))
	ignoreSpecials := true
	if _, ok := cfg["ignoreSpecials"]; ok {
		ignoreSpecials = cfg.Bool("ignoreSpecials")
	}

	libs, err := client.tvLibraries(ctx)
	if err != nil {
		return nil, err
	}
	if len(libs) == 0 {
		return nil, errors.New("没有找到剧集类媒体库")
	}
	rep := &report{GeneratedAt: time.Now().Unix(), TimeZone: a.loc.String(), HostVersion: h.Server().Version}
	for _, l := range libs {
		rep.Libraries = append(rep.Libraries, l.Name)
	}
	if n, err := client.hostEpisodeCount(ctx); err == nil {
		rep.HostEpisodeCount = n
	} else {
		h.Warn("读取宿主单集总数失败，跳过对账", "error", err.Error())
	}

	for i, lib := range libs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		seriesList, err := client.series(ctx, lib.ID)
		if err != nil {
			return nil, fmt.Errorf("读取媒体库「%s」的剧集失败：%w", lib.Name, err)
		}
		eps, err := client.episodes(ctx, lib.ID)
		if err != nil {
			return nil, fmt.Errorf("读取媒体库「%s」的单集失败：%w", lib.Name, err)
		}
		rep.EnumeratedCount += len(eps)
		known := map[string]bool{}
		for _, s := range seriesList {
			known[s.ID] = true
		}
		bySeries := map[string][]item{}
		orphans := map[string]*orphanGroup{}
		for _, e := range eps {
			if !known[e.SeriesID] {
				g := orphans[e.SeriesID]
				if g == nil {
					g = &orphanGroup{Library: lib.Name, SeriesID: e.SeriesID, SeriesName: e.SeriesName, SamplePath: e.Path, SampleName: e.Name}
					orphans[e.SeriesID] = g
				}
				g.Count++
				if e.ParentIndexNumber == nil {
					g.NoSeason++
				}
				if e.IndexNumber == nil {
					g.NoEpisodeNo++
				}
				continue
			}
			bySeries[e.SeriesID] = append(bySeries[e.SeriesID], e)
		}
		for _, s := range seriesList {
			rep.Series = append(rep.Series, buildSeriesReport(s, bySeries[s.ID], lib.Name, ignoreSpecials))
		}
		for _, g := range orphans {
			rep.Orphans = append(rep.Orphans, *g)
		}
		if progress != nil {
			progress(float64(i+1) * 100 / float64(len(libs)))
		}
	}
	summarize(rep)
	if err := a.save(h, rep); err != nil {
		return nil, fmt.Errorf("保存报告失败：%w", err)
	}
	return rep, nil
}

func (a *app) summaryLine(rep *report) string {
	return fmt.Sprintf("扫描 %d 个剧集库、%d 部剧、%d 集：有问题的剧 %d 部 / %d 季，确认缺集 %d，重复 %d，无集号 %d 条，待确认 %d 季，孤儿集 %d 条",
		len(rep.Libraries), rep.SeriesCount, rep.EpisodeCount, rep.IssueSeries, rep.IssueSeasons,
		rep.MissingEpisodes, rep.DuplicateEpisodes, rep.UnnumberedCount, rep.PendingSeasons, rep.OrphanEpisodes)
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

func (a *app) handleReport(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if resp := requireAdmin(r); resp != nil {
		return resp
	}
	a.repMu.RLock()
	rep := a.rep
	a.repMu.RUnlock()
	return sdk.JSON(http.StatusOK, map[string]any{"scanning": a.scanning.Load(), "report": rep})
}

func (a *app) handleScan(h *sdk.Host, r *sdk.Request) *sdk.Response {
	if resp := requireAdmin(r); resp != nil {
		return resp
	}
	rep, err := a.scan(r.Context, h, nil)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return sdk.JSON(http.StatusOK, map[string]any{"scanning": true, "error": "扫描被取消"})
		}
		return sdk.JSON(http.StatusBadGateway, map[string]string{"error": err.Error()})
	}
	line := a.summaryLine(rep)
	_ = h.Activity(r.Context, "缺集检查", line, "info")
	h.Info("扫描完成", "series", rep.SeriesCount, "episodes", rep.EpisodeCount, "issueSeries", rep.IssueSeries)
	return sdk.JSON(http.StatusOK, map[string]any{"scanning": false, "summary": line, "report": rep})
}

// ───── 计划任务 ─────

func (a *app) taskScan(h *sdk.Host, t *sdk.Task) (string, error) {
	rep, err := a.scan(t.Context, h, t.Progress)
	if err != nil {
		return "", err
	}
	line := a.summaryLine(rep)
	_ = h.Activity(t.Context, "缺集检查", line, "info")
	return line, nil
}
