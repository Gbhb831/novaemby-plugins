// 状态与映射的持久化（插件数据目录，升级保留）。
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// markRec 一个豆瓣条目的同步记录（键 = 豆瓣条目 ID）。
type markRec struct {
	Status     string `json:"status"` // wish / done
	CreateTime string `json:"createTime"`
	Title      string `json:"title"`
	Year       string `json:"year"`
	ItemID     string `json:"itemId"` // 匹配到的 Emby 条目（空 = 未匹配）
	Season     int    `json:"season,omitempty"`
	Action     string `json:"action"` // favorite / played / reverse / ""
	AppliedAt  int64  `json:"appliedAt"`
}

// mapping 豆瓣条目 → IMDb / Emby 条目 的永久缓存（键 = 豆瓣条目 ID）。
type mapping struct {
	Imdb   string `json:"imdb,omitempty"`
	NoImdb bool   `json:"noImdb,omitempty"` // 条目页确认没有 IMDb 号
	ItemID string `json:"itemId,omitempty"`
	Season int    `json:"season,omitempty"`
	Title  string `json:"title"`
	Year   string `json:"year"`
	Manual bool   `json:"manual,omitempty"`
	At     int64  `json:"at"`
}

type logEntry struct {
	At    int64  `json:"at"`
	Level string `json:"level"`
	Msg   string `json:"msg"`
}

// state 同步状态。
type state struct {
	UID              string              `json:"uid"`
	UserID           string              `json:"userId"`   // Emby 对外用户 ID
	UserName         string              `json:"userName"` // 事件里按用户名过滤
	LastSyncAt       int64               `json:"lastSyncAt"`
	LastFullAt       int64               `json:"lastFullAt"`
	LastError        string              `json:"lastError"`
	BannedUntil      int64               `json:"bannedUntil"`
	Marks            map[string]*markRec `json:"marks"`
	Ignored          map[string]bool     `json:"ignored"`
	ReverseBaselined bool                `json:"reverseBaselined"`
	ForwardComplete  bool                `json:"forwardComplete"` // 两个列表都完整遍历过（全量收尾）
	FavBaseline      map[string]bool     `json:"favBaseline"`     // 收藏基线（取消联动用；nil=未建立）
	UnfavOps         int                 `json:"unfavOps"`        // 累计取消收藏次数
	UnwishOps        int                 `json:"unwishOps"`       // 累计取消豆瓣想看次数
	ReversePlayed    map[string]bool     `json:"reversePlayed"`   // 已看基线（Emby 条目 ID）
	FavOps           int                 `json:"favOps"`
	PlayedOps        int                 `json:"playedOps"`
	ReversePushed    int                 `json:"reversePushed"`
	Log              []logEntry          `json:"log"`
}

func newState() *state {
	return &state{Marks: map[string]*markRec{}, Ignored: map[string]bool{}, ReversePlayed: map[string]bool{}}
}

// addLog 记一条页面可见的日志（调用方持有 a.mu）。
func (a *app) addLog(level, msg string) {
	a.st.Log = append(a.st.Log, logEntry{At: time.Now().Unix(), Level: level, Msg: msg})
	if len(a.st.Log) > 60 {
		a.st.Log = a.st.Log[len(a.st.Log)-60:]
	}
}

// persist 原子写 state.json 和 mapping.json（调用方持有 a.mu）。
func (a *app) persist(h dataDirer) error {
	if err := writeJSON(filepath.Join(h.DataDir(), "state.json"), a.st); err != nil {
		return err
	}
	return writeJSON(filepath.Join(h.DataDir(), "mapping.json"), a.mp)
}

type dataDirer interface{ DataDir() string }

func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// load 启动时读回状态和映射。
func (a *app) load(dir string) error {
	var st state
	if b, err := os.ReadFile(filepath.Join(dir, "state.json")); err == nil {
		if err := json.Unmarshal(b, &st); err != nil {
			return fmt.Errorf("state.json 损坏：%w", err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if st.Marks == nil {
		st.Marks = map[string]*markRec{}
	}
	if st.Ignored == nil {
		st.Ignored = map[string]bool{}
	}
	if st.ReversePlayed == nil {
		st.ReversePlayed = map[string]bool{}
	}
	mp := map[string]*mapping{}
	if b, err := os.ReadFile(filepath.Join(dir, "mapping.json")); err == nil {
		if err := json.Unmarshal(b, &mp); err != nil {
			return fmt.Errorf("mapping.json 损坏：%w", err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	a.st, a.mp = &st, mp
	return nil
}
