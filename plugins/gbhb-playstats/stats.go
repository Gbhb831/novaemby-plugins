// 统计聚合：全部按需从会话记录计算，不额外落盘。
package main

import (
	"sort"
	"time"
)

// Summary 概览。
type Summary struct {
	Days             int     `json:"days"`
	Sessions         int     `json:"sessions"`
	WatchedSeconds   int64   `json:"watchedSeconds"`
	Users            int     `json:"users"`
	Items            int     `json:"items"`
	Completed        int     `json:"completed"`
	CompletionRate   float64 `json:"completionRate"` // 0–100
	AvgWatchedSecond int64   `json:"avgWatchedSeconds"`
	ActiveNow        int     `json:"activeNow"`
	TotalRecords     int     `json:"totalRecords"`
	FirstAt          int64   `json:"firstAt"`
	LastAt           int64   `json:"lastAt"`
	GeneratedAt      int64   `json:"generatedAt"`
	TimeZone         string  `json:"timeZone"`
}

// UserStat 按用户。
type UserStat struct {
	UserID         string `json:"userId"`
	UserName       string `json:"userName"`
	Sessions       int    `json:"sessions"`
	WatchedSeconds int64  `json:"watchedSeconds"`
	Items          int    `json:"items"`
	Completed      int    `json:"completed"`
	LastAt         int64  `json:"lastAt"`
}

// DeviceStat 按客户端 / 设备。
type DeviceStat struct {
	Client         string `json:"client"`
	DeviceName     string `json:"deviceName"`
	Sessions       int    `json:"sessions"`
	WatchedSeconds int64  `json:"watchedSeconds"`
	Users          int    `json:"users"`
	LastAt         int64  `json:"lastAt"`
}

// ItemStat 按内容（剧集按剧名归并）。
type ItemStat struct {
	Key            string `json:"key"`
	Title          string `json:"title"`
	Type           string `json:"type"`
	Sessions       int    `json:"sessions"`
	WatchedSeconds int64  `json:"watchedSeconds"`
	Users          int    `json:"users"`
	Completed      int    `json:"completed"`
	LastAt         int64  `json:"lastAt"`
}

// DayStat 按自然日。
type DayStat struct {
	Date           string `json:"date"`
	WatchedSeconds int64  `json:"watchedSeconds"`
	Sessions       int    `json:"sessions"`
	Users          int    `json:"users"`
}

// Heatmap 星期（0 = 周一） × 小时（0–23）的观看秒数。
type Heatmap struct {
	Weekdays []string  `json:"weekdays"`
	Seconds  [][]int64 `json:"seconds"`
	Max      int64     `json:"max"`
}

// filterSince 取最近 days 天内开始的会话（days <= 0 表示全部）。
func filterSince(all []*Session, days int, now time.Time) []*Session {
	if days <= 0 {
		return all
	}
	cut := now.AddDate(0, 0, -days).Unix()
	out := make([]*Session, 0, len(all))
	for _, s := range all {
		if s.StartedAt >= cut {
			out = append(out, s)
		}
	}
	return out
}

func buildSummary(ss []*Session, days, activeNow, total int, loc *time.Location, now time.Time) Summary {
	sum := Summary{Days: days, Sessions: len(ss), ActiveNow: activeNow, TotalRecords: total,
		GeneratedAt: now.Unix(), TimeZone: loc.String()}
	users := map[string]struct{}{}
	items := map[string]struct{}{}
	for _, s := range ss {
		sum.WatchedSeconds += s.WatchedSeconds()
		users[s.UserID] = struct{}{}
		items[itemKey(s)] = struct{}{}
		if s.Completed {
			sum.Completed++
		}
		if sum.FirstAt == 0 || s.StartedAt < sum.FirstAt {
			sum.FirstAt = s.StartedAt
		}
		if s.StartedAt > sum.LastAt {
			sum.LastAt = s.StartedAt
		}
	}
	sum.Users, sum.Items = len(users), len(items)
	if len(ss) > 0 {
		sum.AvgWatchedSecond = sum.WatchedSeconds / int64(len(ss))
		sum.CompletionRate = float64(sum.Completed) * 100 / float64(len(ss))
	}
	return sum
}

func itemKey(s *Session) string {
	if s.SeriesID != "" {
		return "series:" + s.SeriesID
	}
	if s.ItemID != "" {
		return "item:" + s.ItemID
	}
	return "name:" + s.ItemName
}

func byUser(ss []*Session) []UserStat {
	type acc struct {
		st    UserStat
		items map[string]struct{}
	}
	m := map[string]*acc{}
	for _, s := range ss {
		a := m[s.UserID]
		if a == nil {
			a = &acc{st: UserStat{UserID: s.UserID, UserName: s.UserName}, items: map[string]struct{}{}}
			m[s.UserID] = a
		}
		if a.st.UserName == "" {
			a.st.UserName = s.UserName
		}
		a.st.Sessions++
		a.st.WatchedSeconds += s.WatchedSeconds()
		a.items[itemKey(s)] = struct{}{}
		if s.Completed {
			a.st.Completed++
		}
		if s.StartedAt > a.st.LastAt {
			a.st.LastAt = s.StartedAt
		}
	}
	out := make([]UserStat, 0, len(m))
	for _, a := range m {
		a.st.Items = len(a.items)
		out = append(out, a.st)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].WatchedSeconds != out[j].WatchedSeconds {
			return out[i].WatchedSeconds > out[j].WatchedSeconds
		}
		return out[i].UserName < out[j].UserName
	})
	return out
}

func byDevice(ss []*Session) []DeviceStat {
	type key struct{ client, device string }
	type acc struct {
		st    DeviceStat
		users map[string]struct{}
	}
	m := map[key]*acc{}
	for _, s := range ss {
		k := key{s.Client, s.DeviceName}
		a := m[k]
		if a == nil {
			a = &acc{st: DeviceStat{Client: s.Client, DeviceName: s.DeviceName}, users: map[string]struct{}{}}
			m[k] = a
		}
		a.st.Sessions++
		a.st.WatchedSeconds += s.WatchedSeconds()
		a.users[s.UserID] = struct{}{}
		if s.StartedAt > a.st.LastAt {
			a.st.LastAt = s.StartedAt
		}
	}
	out := make([]DeviceStat, 0, len(m))
	for _, a := range m {
		a.st.Users = len(a.users)
		out = append(out, a.st)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].WatchedSeconds != out[j].WatchedSeconds {
			return out[i].WatchedSeconds > out[j].WatchedSeconds
		}
		return out[i].Client < out[j].Client
	})
	return out
}

func byItem(ss []*Session, limit int) []ItemStat {
	type acc struct {
		st    ItemStat
		users map[string]struct{}
	}
	m := map[string]*acc{}
	for _, s := range ss {
		k := itemKey(s)
		a := m[k]
		if a == nil {
			title, typ := s.ItemName, s.ItemType
			if s.SeriesName != "" {
				title, typ = s.SeriesName, "Series"
			}
			a = &acc{st: ItemStat{Key: k, Title: title, Type: typ}, users: map[string]struct{}{}}
			m[k] = a
		}
		a.st.Sessions++
		a.st.WatchedSeconds += s.WatchedSeconds()
		a.users[s.UserID] = struct{}{}
		if s.Completed {
			a.st.Completed++
		}
		if s.StartedAt > a.st.LastAt {
			a.st.LastAt = s.StartedAt
		}
	}
	out := make([]ItemStat, 0, len(m))
	for _, a := range m {
		a.st.Users = len(a.users)
		out = append(out, a.st)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].WatchedSeconds != out[j].WatchedSeconds {
			return out[i].WatchedSeconds > out[j].WatchedSeconds
		}
		return out[i].Title < out[j].Title
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func byDay(ss []*Session, days int, loc *time.Location, now time.Time) []DayStat {
	if days <= 0 {
		days = 30
	}
	today := now.In(loc)
	start := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -(days - 1))
	idx := map[string]int{}
	out := make([]DayStat, days)
	for i := 0; i < days; i++ {
		d := start.AddDate(0, 0, i)
		out[i] = DayStat{Date: d.Format("2006-01-02")}
		idx[out[i].Date] = i
	}
	users := make([]map[string]struct{}, days)
	for _, s := range ss {
		i, ok := idx[s.StartedAtTime(loc).Format("2006-01-02")]
		if !ok {
			continue
		}
		out[i].Sessions++
		out[i].WatchedSeconds += s.WatchedSeconds()
		if users[i] == nil {
			users[i] = map[string]struct{}{}
		}
		users[i][s.UserID] = struct{}{}
	}
	for i := range out {
		out[i].Users = len(users[i])
	}
	return out
}

// StartedAtTime 把开始时间转成宿主时区。
func (s *Session) StartedAtTime(loc *time.Location) time.Time {
	return time.Unix(s.StartedAt, 0).In(loc)
}

func heatmap(ss []*Session, loc *time.Location) Heatmap {
	hm := Heatmap{Weekdays: []string{"周一", "周二", "周三", "周四", "周五", "周六", "周日"}}
	hm.Seconds = make([][]int64, 7)
	for i := range hm.Seconds {
		hm.Seconds[i] = make([]int64, 24)
	}
	for _, s := range ss {
		t := s.StartedAtTime(loc)
		wd := (int(t.Weekday()) + 6) % 7 // 周一 = 0
		hm.Seconds[wd][t.Hour()] += s.WatchedSeconds()
	}
	for _, row := range hm.Seconds {
		for _, v := range row {
			if v > hm.Max {
				hm.Max = v
			}
		}
	}
	return hm
}
