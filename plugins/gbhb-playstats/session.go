// 播放会话的记录模型与本地存储（数据目录下的 sessions.jsonl）。
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// Session 一次播放会话的统计记录。字段名与 JSON 键一一对应（插件自己编译，不需要混淆，这里保持可读）。
type Session struct {
	ID            string `json:"id"`
	UserID        string `json:"userId"`
	UserName      string `json:"userName"`
	Client        string `json:"client"`
	DeviceName    string `json:"deviceName"`
	ItemID        string `json:"itemId"`
	ItemName      string `json:"itemName"`
	ItemType      string `json:"itemType"`
	SeriesID      string `json:"seriesId,omitempty"`
	SeriesName    string `json:"seriesName,omitempty"`
	SeasonNumber  *int   `json:"seasonNumber,omitempty"`
	EpisodeNumber *int   `json:"episodeNumber,omitempty"`
	LibraryID     string `json:"libraryId,omitempty"`
	StartedAt     int64  `json:"startedAt"` // Unix 秒
	EndedAt       int64  `json:"endedAt"`   // Unix 秒
	WatchedTicks  int64  `json:"watchedTicks"`
	PositionTicks int64  `json:"positionTicks"`
	RuntimeTicks  int64  `json:"runtimeTicks"`
	Completed     bool   `json:"completed"`
	Incomplete    bool   `json:"incomplete,omitempty"` // 没收到停止事件就被保存的会话
	Bitrate       int64  `json:"bitrate,omitempty"`
	Container     string `json:"container,omitempty"`
}

// WatchedSeconds 实际观看时长（秒）。
func (s *Session) WatchedSeconds() int64 { return s.WatchedTicks / 10_000_000 }

// Title 用于展示的标题：剧集显示「剧名 S01E02 集名」。
func (s *Session) Title() string {
	if s.SeriesName != "" && s.SeasonNumber != nil && s.EpisodeNumber != nil {
		return fmt.Sprintf("%s S%02dE%02d %s", s.SeriesName, *s.SeasonNumber, *s.EpisodeNumber, s.ItemName)
	}
	if s.SeriesName != "" {
		return s.SeriesName + " · " + s.ItemName
	}
	return s.ItemName
}

// Store 会话记录：内存里一份（按开始时间升序），磁盘上一份 JSONL。
type Store struct {
	mu       sync.RWMutex
	path     string
	sessions []*Session
	byID     map[string]*Session
	gen      uint64 // 每次变化 +1，用于让统计缓存失效
	badLines int    // 读入时跳过的损坏行数
}

// OpenStore 打开（或创建）存储文件并读入已有记录。
func OpenStore(path string) (*Store, error) {
	st := &Store{path: path, byID: map[string]*Session{}}
	if err := st.load(); err != nil {
		return nil, err
	}
	return st, nil
}

func (st *Store) load() error {
	f, err := os.Open(st.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	bad := 0
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var s Session
		if err := json.Unmarshal(line, &s); err != nil || s.ID == "" {
			bad++ // 损坏的行（例如上次写入被中断）跳过，不影响其它记录
			continue
		}
		if _, dup := st.byID[s.ID]; dup {
			continue
		}
		st.byID[s.ID] = &s
		st.sessions = append(st.sessions, &s)
	}
	sort.SliceStable(st.sessions, func(i, j int) bool { return st.sessions[i].StartedAt < st.sessions[j].StartedAt })
	st.gen++
	if bad > 0 {
		st.badLines = bad
	}
	return nil
}

// BadLines 读入时跳过的损坏行数（只读，初始化后使用）。
func (st *Store) BadLines() int { return st.badLines }

// Append 追加一条记录（内存 + 磁盘）。已存在的 ID 忽略。
func (st *Store) Append(s *Session) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if _, dup := st.byID[s.ID]; dup {
		return nil
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(st.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	st.byID[s.ID] = s
	st.sessions = append(st.sessions, s)
	st.gen++
	return nil
}

// Replace 用新的记录集合整体替换（清理、清空时使用）：先写临时文件，成功后再替换。
func (st *Store) Replace(list []*Session) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	tmp := st.path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	for _, s := range list {
		b, err := json.Marshal(s)
		if err != nil {
			f.Close()
			os.Remove(tmp)
			return err
		}
		if _, err := w.Write(append(b, '\n')); err != nil {
			f.Close()
			os.Remove(tmp)
			return err
		}
	}
	if err := w.Flush(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, st.path); err != nil {
		os.Remove(tmp)
		return err
	}
	st.sessions = make([]*Session, 0, len(list))
	st.byID = make(map[string]*Session, len(list))
	for _, s := range list {
		st.sessions = append(st.sessions, s)
		st.byID[s.ID] = s
	}
	sort.SliceStable(st.sessions, func(i, j int) bool { return st.sessions[i].StartedAt < st.sessions[j].StartedAt })
	st.gen++
	return nil
}

// Snapshot 返回当前所有记录的副本（按开始时间升序）和代数。
func (st *Store) Snapshot() ([]*Session, uint64) {
	st.mu.RLock()
	defer st.mu.RUnlock()
	out := make([]*Session, len(st.sessions))
	copy(out, st.sessions)
	return out, st.gen
}

// Len 记录条数。
func (st *Store) Len() int {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return len(st.sessions)
}

// DataPath 数据文件路径（展示用）。
func (st *Store) DataPath() string { return filepath.Clean(st.path) }
