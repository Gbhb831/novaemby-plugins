// 同步编排：豆瓣 → Emby（增量/全量），Emby 看完 → 豆瓣（事件 + 对账）。
package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Mzxya/novaemby-plugins/sdk"
)

const (
	interestPageSize = 50
	maxPages         = 400 // 安全上限：2 万条标记
	reverseCap       = 30  // 单次运行最多回写豆瓣的条数
	fullPageBudget   = 150 // 全量模式单次运行的豆瓣请求预算（防风控，剩下的下次继续）
)

// runSync 一次同步。full = 全量对账。
func (a *app) runSync(ctx context.Context, h *sdk.Host, full bool) (string, error) {
	if !a.syncing.CompareAndSwap(false, true) {
		return "", errors.New("上一次同步还在进行")
	}
	defer a.syncing.Store(false)

	cfg := h.Config()
	dc, err := a.client(h)
	if err != nil {
		return "", err
	}
	hc := newHostClient(cfg.String("hostUrl"), cfg.String("apiKey"))
	u, err := hc.resolveUser(ctx, cfg.String("embyUser"))
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	a.st.UID, a.st.UserID, a.st.UserName = dc.ci.UID, u.ID, u.Name
	banned := a.st.BannedUntil > time.Now().Unix()
	fav0, played0, rev0 := a.st.FavOps, a.st.PlayedOps, a.st.ReversePushed
	a.mu.Unlock()
	if banned {
		return "", fmt.Errorf("%w（至 %s）", errBanned, time.Unix(a.st.BannedUntil, 0).In(a.loc).Format("01-02 15:04"))
	}

	items, err := hc.mediaItems(ctx)
	if err != nil {
		return "", a.fail(h, err)
	}
	idx := buildIndex(items)
	h.Info("开始同步豆瓣", "full", full, "libraryItems", len(items), "user", u.Name)

	seen := map[string]bool{}
	budget := fullPageBudget
	if !full {
		budget = maxPages * 2
	}
	unlink := cfg.Bool("unlinkWish")
	// frodo 返回混合列表（忽略 status），只遍历一次，按条目自带状态分发。
	used, doneAll, err := a.forwardStatus(ctx, h, dc, hc, idx, u.ID, "", full, seen, budget)
	if err != nil {
		return "", a.fail(h, err)
	}
	complete := doneAll
	_ = used
	if full && complete {
		a.mu.Lock()
		for id, m := range a.st.Marks {
			if seen[id] || m.Action == "reverse" {
				continue
			}
			// 豆瓣上已删除的标记：取消联动开启时，想看→同步取消收藏；其余只清记录。
			if unlink && m.Status == "wish" && m.ItemID != "" {
				if err := hc.removeFavorite(ctx, u.ID, m.ItemID); err != nil {
					h.Warn("取消收藏失败", "item", m.Title, "error", err.Error())
				} else {
					a.st.UnfavOps++
					a.addLog("info", fmt.Sprintf("豆瓣取消想看，同步取消收藏：《%s》", m.Title))
				}
			}
			delete(a.st.Marks, id)
		}
		a.st.ForwardComplete = true
		a.mu.Unlock()
	}
	if cfg.Bool("reverseSync") {
		if err := a.reverseReconcile(ctx, h, dc, hc, u.ID); err != nil {
			return "", a.fail(h, err)
		}
	}
	if unlink {
		if err := a.unlinkFavorites(ctx, h, dc, hc, u.ID); err != nil {
			return "", a.fail(h, err)
		}
	}

	a.mu.Lock()
	now := time.Now().Unix()
	a.st.LastSyncAt = now
	a.st.LastError = ""
	if full {
		a.st.LastFullAt = now
	}
	wish, done, unmatched := a.counts()
	summary := fmt.Sprintf("豆瓣想看 %d / 已看 %d，未匹配 %d；本次收藏 %d、标已看 %d、回写豆瓣 %d",
		wish, done, unmatched, a.st.FavOps-fav0, a.st.PlayedOps-played0, a.st.ReversePushed-rev0)
	a.addLog("info", summary)
	_ = a.persist(h)
	a.mu.Unlock()
	_ = h.Activity(ctx, "豆瓣同步", summary, "info")
	return summary, nil
}

// counts 统计（调用方持有 a.mu）。
func (a *app) counts() (wish, done, unmatched int) {
	for id, m := range a.st.Marks {
		if a.st.Ignored[id] {
			continue
		}
		switch m.Status {
		case "wish":
			wish++
		case "done":
			done++
		}
		if m.ItemID == "" {
			unmatched++
		}
	}
	return
}

func (a *app) fail(h *sdk.Host, err error) error {
	a.mu.Lock()
	a.st.LastError = err.Error()
	a.addLog("error", err.Error())
	_ = a.persist(h)
	a.mu.Unlock()
	return err
}

// markUnchanged 这条标记是否已经处理过且无需再动（调用方持有 a.mu）。
func (a *app) markUnchanged(id string, in interest) bool {
	m := a.st.Marks[id]
	if m == nil || m.AppliedAt == 0 {
		return false
	}
	if a.st.Ignored[id] {
		return true
	}
	return m.Status == in.Status && m.CreateTime == in.CreateTime && m.ItemID != ""
}

// forwardStatus 拉混合标记列表并应用。返回消耗的豆瓣请求数和是否遍历完。
// 注意：frodo 单页实际最多返 49 条（即使 count=50），total 不可靠，用空页判断结束。
func (a *app) forwardStatus(ctx context.Context, h *sdk.Host, dc *doubanClient, hc *hostClient, idx *libIndex, userID, status string, full bool, seen map[string]bool, budget int) (int, bool, error) {
	start, used := 0, 0
	for page := 0; page < maxPages; page++ {
		if err := ctx.Err(); err != nil {
			return used, false, err
		}
		if used >= budget {
			return used, false, nil // 预算用完，下次继续
		}
		p, err := dc.interests(ctx, status, start, interestPageSize)
		used++
		if err != nil {
			return used, false, err
		}
		if page == 0 {
			h.Debug("豆瓣列表首页", "total", p.Total, "count", len(p.Interests))
		}
		if len(p.Interests) == 0 {
			return used, true, nil
		}
		allKnown := true
		for _, in := range p.Interests {
			if in.Status != "wish" && in.Status != "done" {
				continue // do（在看）等其它状态不处理
			}
			id := string(in.Subject.ID)
			seen[id] = true
			a.mu.Lock()
			known := a.markUnchanged(id, in)
			// 旧版本可能把状态存错（如 "mark"）：纠正为归一化后的状态，
			// 匹配过的补写收藏/已看，没匹配的重新走处理。
			if m := a.st.Marks[id]; m != nil {
				if m.Status != in.Status {
					m.Status = in.Status
					if m.AppliedAt > 0 {
						known = false
					}
				} else if m.ItemID == "" && !a.st.Ignored[id] {
					known = false // 未匹配的每次重试（匹配离线，不耗豆瓣请求）
				}
			}
			a.mu.Unlock()
			if known {
				continue
			}
			allKnown = false
			if err := a.processInterest(ctx, h, dc, hc, idx, userID, in); err != nil {
				return used, false, err
			}
		}
		start += len(p.Interests)
		if !full && allKnown && start >= interestPageSize*4 {
			// 增量保护：连续多页全旧即停。列表按标记时间倒序，新标记在最前。
			return used, false, nil
		}
	}
	return used, false, nil
}

// processInterest 处理一条豆瓣标记：补 IMDb 缓存 → 匹配 → 应用。
func (a *app) processInterest(ctx context.Context, h *sdk.Host, dc *doubanClient, hc *hostClient, idx *libIndex, userID string, in interest) error {
	id := string(in.Subject.ID)
	a.mu.Lock()
	if a.st.Ignored[id] {
		a.mu.Unlock()
		return nil
	}
	mp := a.mp[id]
	m := a.st.Marks[id]
	a.mu.Unlock()

	// IMDb 号缓存（只查一次，永久有效）
	if mp == nil || (mp.ItemID == "" && mp.Imdb == "" && !mp.NoImdb && !mp.Manual) {
		imdb, err := dc.subjectImdb(ctx, id)
		if err != nil {
			return err
		}
		a.mu.Lock()
		if mp = a.mp[id]; mp == nil {
			mp = &mapping{Title: in.Subject.Title, Year: string(in.Subject.Year)}
			a.mp[id] = mp
		}
		if imdb != "" {
			mp.Imdb = imdb
		} else {
			mp.NoImdb = true
		}
		mp.At = time.Now().Unix()
		a.mu.Unlock()
	}

	// 匹配库内条目
	a.mu.Lock()
	cachedItem, cachedSeason := mp.ItemID, mp.Season
	a.mu.Unlock()
	var res matchResult
	if cachedItem != "" && idx.byID[cachedItem] != nil {
		res = matchResult{ItemID: cachedItem, Season: cachedSeason, Via: "cache"}
	} else {
		res = matchSubject(idx, in.Subject, mp.Imdb)
	}

	if res.ItemID == "" {
		a.mu.Lock()
		if m = a.st.Marks[id]; m == nil {
			m = &markRec{}
			a.st.Marks[id] = m
		}
		m.Status, m.CreateTime, m.Title, m.Year = in.Status, in.CreateTime, in.Subject.Title, string(in.Subject.Year)
		m.ItemID, m.Action, m.AppliedAt = "", "", time.Now().Unix()
		_ = a.persist(h)
		a.mu.Unlock()
		return nil
	}

	// 已应用过且没变化：不重复写 Emby
	if m != nil && m.Status == in.Status && m.CreateTime == in.CreateTime && m.ItemID == res.ItemID && m.AppliedAt > 0 {
		return nil
	}
	return a.applyMark(ctx, h, hc, userID, id, in, res)
}

// applyMark 把一条豆瓣标记写到 Emby（想看→收藏，已看→标记已看）。
func (a *app) applyMark(ctx context.Context, h *sdk.Host, hc *hostClient, userID, id string, in interest, res matchResult) error {
	target, action := res.ItemID, "favorite"
	if in.Status == "done" {
		action = "played"
		if res.Season > 0 {
			if sid := a.seasonItemID(ctx, hc, userID, res.ItemID, res.Season); sid != "" {
				target = sid
			}
		}
	}
	var err error
	if action == "favorite" {
		err = hc.addFavorite(ctx, userID, target)
	} else {
		err = hc.markPlayed(ctx, userID, target)
	}
	if err != nil {
		return fmt.Errorf("写 Emby 失败（%s %s）：%w", action, target, err)
	}
	a.mu.Lock()
	m := a.st.Marks[id]
	if m == nil {
		m = &markRec{}
		a.st.Marks[id] = m
	}
	m.Status, m.CreateTime = in.Status, in.CreateTime
	m.Title, m.Year = in.Subject.Title, string(in.Subject.Year)
	m.ItemID, m.Season, m.Action, m.AppliedAt = res.ItemID, res.Season, action, time.Now().Unix()
	if mp := a.mp[id]; mp != nil {
		mp.ItemID, mp.Season = res.ItemID, res.Season
	}
	if action == "played" {
		a.st.PlayedOps++
		a.st.ReversePlayed[res.ItemID] = true // 豆瓣已看的不会再回写
		if target != res.ItemID {
			a.st.ReversePlayed[target] = true
		}
	} else {
		a.st.FavOps++
	}
	_ = a.persist(h)
	a.mu.Unlock()
	return nil
}

// reverseReconcile 对账：目标用户新看完的 → 豆瓣已看。
func (a *app) reverseReconcile(ctx context.Context, h *sdk.Host, dc *doubanClient, hc *hostClient, userID string) error {
	played, err := hc.playedItems(ctx, userID)
	if err != nil {
		return err
	}
	a.mu.Lock()
	if !a.st.ReverseBaselined {
		for _, it := range played {
			a.st.ReversePlayed[it.ID] = true
		}
		a.st.ReverseBaselined = true
		a.addLog("info", fmt.Sprintf("回写基线已建立：%d 部历史已看不回写豆瓣，之后新看完的才回写", len(played)))
		_ = a.persist(h)
		a.mu.Unlock()
		return nil
	}
	var fresh []item
	for _, it := range played {
		if !a.st.ReversePlayed[it.ID] {
			fresh = append(fresh, it)
		}
	}
	a.mu.Unlock()
	if len(fresh) > reverseCap {
		h.Info("新看完条目较多，本次只回写一部分", "total", len(fresh), "cap", reverseCap)
		fresh = fresh[:reverseCap]
	}
	pushed := map[string]bool{}
	for i := range fresh {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := a.pushDone(ctx, h, dc, hc, userID, &fresh[i])
		if err != nil {
			if errors.Is(err, errBanned) || errors.Is(err, context.Canceled) {
				return err
			}
			h.Warn("回写豆瓣失败", "item", fresh[i].Name, "error", err.Error())
			a.mu.Lock()
			a.addLog("warn", fmt.Sprintf("回写《%s》失败：%v", fresh[i].Name, err))
			a.mu.Unlock()
			continue // 失败的留在基线外，下次重试
		}
		// 写成功、或确认豆瓣没有对应条目（已记日志），都算处理完
		pushed[fresh[i].ID] = true
	}
	// 刷新基线为当前已看集合（取消已看的条目移出基线，重新看完会再次回写）；
	// 超出本次上限没来得及回写的留在基线外，下次继续。
	a.mu.Lock()
	np := map[string]bool{}
	for _, it := range played {
		np[it.ID] = true
	}
	for _, it := range fresh {
		if !pushed[it.ID] {
			delete(np, it.ID)
		}
	}
	a.st.ReversePlayed = np
	_ = a.persist(h)
	a.mu.Unlock()
	return nil
}

// unlinkFavorites 取消联动：库里取消了收藏（且该片在豆瓣是想看）→ 取消豆瓣想看。
// 首次开启只建收藏基线，不回溯取消；之后新取消的才联动。单次上限 reverseCap。
func (a *app) unlinkFavorites(ctx context.Context, h *sdk.Host, dc *doubanClient, hc *hostClient, userID string) error {
	favs, err := hc.favoriteItems(ctx, userID)
	if err != nil {
		return err
	}
	nowFav := map[string]bool{}
	for _, it := range favs {
		nowFav[it.ID] = true
	}
	a.mu.Lock()
	if a.st.FavBaseline == nil {
		a.st.FavBaseline = nowFav
		a.addLog("info", fmt.Sprintf("取消联动基线已建立：%d 部现有收藏不回溯，之后取消收藏才联动豆瓣", len(favs)))
		_ = a.persist(h)
		a.mu.Unlock()
		return nil
	}
	// 找出「基线里有、现在没了」的收藏 → 对应豆瓣想看的取消
	var removed []string
	for id := range a.st.FavBaseline {
		if !nowFav[id] {
			removed = append(removed, id)
		}
	}
	a.mu.Unlock()
	if len(removed) > reverseCap {
		removed = removed[:reverseCap]
	}
	failed := map[string]bool{}
	for _, itemID := range removed {
		if err := ctx.Err(); err != nil {
			return err
		}
		// 找对应的豆瓣想看记录
		a.mu.Lock()
		var doubanID, title string
		for id, m := range a.st.Marks {
			if m.ItemID == itemID && m.Status == "wish" {
				doubanID, title = id, m.Title
				break
			}
		}
		a.mu.Unlock()
		if doubanID == "" {
			continue // 不是豆瓣想看来的收藏，不联动
		}
		if err := dc.unmark(ctx, doubanID); err != nil {
			if errors.Is(err, errBanned) {
				return err
			}
			h.Warn("取消豆瓣想看失败", "item", title, "error", err.Error())
			failed[itemID] = true // 失败的留在基线里，下次重试
			continue
		}
		a.mu.Lock()
		a.st.UnwishOps++
		delete(a.st.Marks, doubanID)
		delete(a.st.FavBaseline, itemID)
		a.addLog("info", fmt.Sprintf("取消收藏，同步取消豆瓣想看：《%s》", title))
		_ = a.persist(h)
		a.mu.Unlock()
	}
	// 刷新基线为当前收藏；失败的保留在基线里（视为仍收藏），下次继续重试。
	a.mu.Lock()
	for id := range failed {
		nowFav[id] = true
	}
	a.st.FavBaseline = nowFav
	_ = a.persist(h)
	a.mu.Unlock()
	return nil
}

// resolveDoubanID 为一个库内条目找豆瓣 ID（回写用）。
func (a *app) resolveDoubanID(ctx context.Context, dc *doubanClient, it *item) (string, error) {
	imdb := it.provider("Imdb")
	a.mu.Lock()
	for id, mp := range a.mp {
		if mp.ItemID == it.ID {
			a.mu.Unlock()
			return id, nil
		}
	}
	if imdb != "" {
		for id, mp := range a.mp {
			if strings.EqualFold(mp.Imdb, imdb) {
				a.mu.Unlock()
				return id, nil
			}
		}
	}
	a.mu.Unlock()
	if d := it.provider("Douban"); d != "" {
		return d, nil
	}
	cands, err := dc.suggest(ctx, it.Name)
	if err != nil {
		return "", err
	}
	picks := pickSuggest(cands, it.Name, it.ProductionYear)
	if len(picks) > 3 {
		picks = picks[:3]
	}
	for _, p := range picks {
		pid := string(p.ID)
		if imdb != "" {
			got, err := dc.subjectImdb(ctx, pid)
			if err != nil {
				return "", err
			}
			if strings.EqualFold(got, imdb) {
				a.mu.Lock()
				if mp := a.mp[pid]; mp != nil {
					mp.Imdb = got
				}
				a.mu.Unlock()
				return pid, nil
			}
			continue
		}
		y, _ := strconv.Atoi(string(p.Year))
		if normTitle(p.Title) == normTitle(it.Name) && (y == 0 || it.ProductionYear == 0 || y == it.ProductionYear) {
			return pid, nil
		}
	}
	return "", nil
}

// pushDone 把一部看完的条目回写豆瓣已看。返回是否真的写到了豆瓣。
func (a *app) pushDone(ctx context.Context, h *sdk.Host, dc *doubanClient, hc *hostClient, userID string, it *item) (bool, error) {
	id, err := a.resolveDoubanID(ctx, dc, it)
	if err != nil {
		return false, err
	}
	if id == "" {
		a.mu.Lock()
		a.addLog("warn", fmt.Sprintf("看完《%s》，但豆瓣没找到对应条目，跳过回写", it.Name))
		_ = a.persist(h)
		a.mu.Unlock()
		return false, nil
	}
	if err := dc.markStatus(ctx, id, "done"); err != nil {
		return false, err
	}
	a.mu.Lock()
	a.st.ReversePushed++
	a.st.ReversePlayed[it.ID] = true
	mp := a.mp[id]
	if mp == nil {
		mp = &mapping{Title: it.Name, Year: strconv.Itoa(it.ProductionYear)}
		a.mp[id] = mp
	}
	mp.ItemID, mp.At = it.ID, time.Now().Unix()
	m := a.st.Marks[id]
	if m == nil {
		m = &markRec{Title: it.Name, Year: strconv.Itoa(it.ProductionYear)}
		a.st.Marks[id] = m
	}
	m.Status, m.ItemID, m.Action, m.AppliedAt = "done", it.ID, "reverse", time.Now().Unix()
	a.addLog("info", fmt.Sprintf("已回写豆瓣已看：《%s》", it.Name))
	_ = a.persist(h)
	a.mu.Unlock()
	return true, nil
}

// ───── 事件 ─────

// onStopped 播放停止且达到已看标准 → 立刻回写豆瓣（异步，不阻塞事件队列）。
func (a *app) onStopped(h *sdk.Host, ev sdk.Event) {
	var e struct {
		Session struct {
			UserName string
			ItemID   int64
		}
		PlayedToCompletion bool
	}
	if ev.Decode(&e) != nil || !e.PlayedToCompletion || e.Session.ItemID == 0 {
		return
	}
	cfg := h.Config()
	if !cfg.Bool("reverseSync") {
		return
	}
	a.mu.Lock()
	uname, uid := a.st.UserName, a.st.UserID
	banned := a.st.BannedUntil > time.Now().Unix()
	a.mu.Unlock()
	if uname == "" || uid == "" || banned || !strings.EqualFold(e.Session.UserName, uname) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		a.reverseOne(ctx, h, cfg, uid, strconv.FormatInt(e.Session.ItemID, 10))
	}()
}

// reverseOne 事件触发的单条回写。internalID 是宿主内部条目 ID。
func (a *app) reverseOne(ctx context.Context, h *sdk.Host, cfg sdk.Config, userID, internalID string) {
	if _, loaded := a.pending.LoadOrStore(internalID, true); loaded {
		return
	}
	defer a.pending.Delete(internalID)
	it, err := h.Item(ctx, internalID)
	if err != nil {
		return
	}
	if it.Type == "Episode" || it.Type == "Season" {
		if it.SeriesID == "" {
			return
		}
		if it, err = h.Item(ctx, it.SeriesID); err != nil {
			return
		}
	}
	if it.Type != "Movie" && it.Type != "Series" {
		return
	}
	hc := newHostClient(cfg.String("hostUrl"), cfg.String("apiKey"))
	ext := findExternal(ctx, hc, it.ProviderIDs)
	if ext == nil {
		return
	}
	a.mu.Lock()
	already := a.st.ReversePlayed[ext.ID]
	a.mu.Unlock()
	if already {
		return
	}
	dc, err := a.client(h)
	if err != nil {
		return
	}
	if _, err := a.pushDone(ctx, h, dc, hc, userID, ext); err != nil && !errors.Is(err, errBanned) {
		h.Warn("看完回写豆瓣失败", "item", ext.Name, "error", err.Error())
	}
}

// findExternal 用内部条目的外部 ID 找到 Emby API 的条目。
func findExternal(ctx context.Context, hc *hostClient, pids map[string]string) *item {
	for _, k := range []struct{ kind, key string }{{"imdb", "Imdb"}, {"tmdb", "Tmdb"}, {"douban", "Douban"}} {
		if v := pids[k.key]; v != "" {
			if it, err := hc.findByProvider(ctx, k.kind, v); err == nil && it != nil {
				return it
			}
		}
	}
	return nil
}

// onItemReady 新片入库：看看能不能补上之前未匹配的豆瓣标记（离线比对，不联网豆瓣）。
func (a *app) onItemReady(h *sdk.Host, ev sdk.Event) {
	var e struct {
		ItemID int64
		Type   string
	}
	if ev.Decode(&e) != nil || e.ItemID == 0 {
		return
	}
	if e.Type != "Movie" && e.Type != "Series" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		it, err := h.Item(ctx, strconv.FormatInt(e.ItemID, 10))
		if err != nil {
			return
		}
		a.mu.Lock()
		hit := ""
		if d := it.ProviderIDs["Douban"]; d != "" {
			if mp := a.mp[d]; mp != nil && mp.ItemID == "" {
				hit = d
			}
		}
		if hit == "" {
			if imdb := it.ProviderIDs["Imdb"]; imdb != "" {
				for id, mp := range a.mp {
					if mp.ItemID == "" && strings.EqualFold(mp.Imdb, imdb) {
						hit = id
						break
					}
				}
			}
		}
		m := a.st.Marks[hit]
		a.mu.Unlock()
		if hit == "" || m == nil {
			return
		}
		cfg := h.Config()
		hc := newHostClient(cfg.String("hostUrl"), cfg.String("apiKey"))
		ext := findExternal(ctx, hc, it.ProviderIDs)
		if ext == nil {
			return
		}
		a.mu.Lock()
		uid := a.st.UserID
		if mp := a.mp[hit]; mp != nil {
			mp.ItemID, mp.At = ext.ID, time.Now().Unix()
		}
		a.mu.Unlock()
		if uid == "" {
			return
		}
		in := interest{Status: m.Status, CreateTime: m.CreateTime, Subject: subject{ID: flexString(hit), Title: m.Title, Year: flexString(m.Year)}}
		if err := a.applyMark(ctx, h, hc, uid, hit, in, matchResult{ItemID: ext.ID}); err != nil {
			h.Warn("新入库条目同步豆瓣标记失败", "item", ext.Name, "error", err.Error())
			return
		}
		a.mu.Lock()
		a.addLog("info", fmt.Sprintf("新入库《%s》匹配到豆瓣标记，已同步", ext.Name))
		_ = a.persist(h)
		a.mu.Unlock()
	}()
}

// onDoubanBanned 宿主刮削被豆瓣风控：共享出口 IP，插件也暂停。
func (a *app) onDoubanBanned(h *sdk.Host) {
	until := time.Now().Add(banCooldown).Unix()
	a.mu.Lock()
	if until > a.st.BannedUntil {
		a.st.BannedUntil = until
	}
	a.addLog("warn", "宿主报告豆瓣风控，插件同步暂停 6 小时")
	_ = a.persist(h)
	a.mu.Unlock()
	if dc := a.currentClient(); dc != nil {
		dc.setBannedUntil(until)
	}
	_ = h.Activity(context.Background(), "豆瓣同步", "豆瓣风控（宿主刮削被限），同步暂停 6 小时", "warn")
}
