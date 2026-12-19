// 豆瓣客户端：frodo 接口（官方 App 同款，带签名）读想看/已看、回写标记，
// 网页接口取条目的 IMDb 号和搜索建议。全程低频 + 风控熔断。
package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	frodoBase    = "https://frodo.douban.com"
	frodoAPIKey  = "0dad551ec0f84ed02907ff5c42e8ec70" // 社区公开的 frodo apikey
	frodoSignKey = "bf7dddc7c9cfe6f7"                 // 社区公开的 frodo 签名密钥
	webBase      = "https://movie.douban.com"
	frodoUA      = "api-client/1 com.douban.frodo/7.22.0.beta9(231) Android/23 product/shark vendor/letv model/Letv X500 brand/letv rom/android network/wifi platform/AndroidPad"
	webUA        = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"
	banCooldown  = 6 * time.Hour
)

// errBanned 豆瓣风控熔断中。
var errBanned = errors.New("豆瓣风控冷却中，已暂停请求")

// cookieInfo 解析后的豆瓣登录态。
type cookieInfo struct {
	Header string // 发给豆瓣的 Cookie 头
	UID    string // 豆瓣用户 ID（dbcl2 冒号前的数字）
	Ck     string // 网页表单用的 ck（可能没有）
}

var (
	reDBCL2  = regexp.MustCompile(`dbcl2=("[^"]*"|[^;\s]*)`)
	reDBVal  = regexp.MustCompile(`^"?(\d+):([^";]+)"?$`)
	reCK     = regexp.MustCompile(`(?:^|;\s*)ck=([^;\s]*)`)
	reIMDbLn = regexp.MustCompile(`imdb\.com/title/(tt\d{7,9})`)
	reIMDbTx = regexp.MustCompile(`(?is)IMDb.{0,200}?(tt\d{7,9})`)
)

// parseDoubanCookie 接受 dbcl2 的值（带不带引号都行）或整段 Cookie。
func parseDoubanCookie(raw string) (cookieInfo, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return cookieInfo{}, errors.New("还没有填豆瓣 Cookie（dbcl2）")
	}
	val := raw
	if m := reDBCL2.FindStringSubmatch(raw); m != nil {
		val = m[1]
	}
	val = strings.Trim(strings.TrimSpace(val), `"`)
	m := reDBVal.FindStringSubmatch(`"` + val + `"`)
	if m == nil {
		return cookieInfo{}, errors.New("豆瓣 Cookie 格式不对：应为 dbcl2 的值，形如 123456789:abcdef…（登录 movie.douban.com 后在浏览器 Cookies 里复制）")
	}
	ci := cookieInfo{UID: m[1], Header: `dbcl2="` + m[1] + ":" + m[2] + `"`}
	if ck := reCK.FindStringSubmatch(raw); ck != nil {
		ci.Ck = ck[1]
		ci.Header += "; ck=" + ck[1]
	}
	return ci, nil
}

// frodoSign frodo 接口签名：base64(HMAC-SHA1(key, "方法&URL编码路径&时间戳"))。
func frodoSign(method, path, ts string) string {
	raw := method + "&" + strings.ReplaceAll(url.QueryEscape(path), "+", "%20") + "&" + ts
	mac := hmac.New(sha1.New, []byte(frodoSignKey))
	mac.Write([]byte(raw))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// flexString 豆瓣的 id / year 有时是字符串有时是数字，统一收成字符串。
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*f = flexString(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err == nil {
		*f = flexString(n.String())
		return nil
	}
	*f = ""
	return nil
}

type subject struct {
	ID      flexString `json:"id"`
	Title   string     `json:"title"`
	Year    flexString `json:"year"`
	Subtype string     `json:"subtype"` // movie / tv
	IsTV    bool       `json:"is_tv"`
}

func (s subject) tv() bool { return s.IsTV || strings.EqualFold(s.Subtype, "tv") }

type interest struct {
	Status     string  `json:"status"` // wish / done / do；列表接口可能不返回，用查询的状态兜底
	CreateTime string  `json:"create_time"`
	Subject    subject `json:"subject"`
}

type interestsPage struct {
	Code      int        `json:"code"`
	Msg       string     `json:"msg"`
	Count     int        `json:"count"`
	Start     int        `json:"start"`
	Total     int        `json:"total"`
	Interests []interest `json:"interests"`
}

type suggestItem struct {
	ID      flexString `json:"id"`
	Title   string     `json:"title"`
	Year    flexString `json:"year"`
	SubTitl string     `json:"sub_title"`
	Type    string     `json:"type"`
}

// doubanClient 带限速和风控熔断的豆瓣客户端。
type doubanClient struct {
	hc     *http.Client
	ci     cookieInfo
	gap    time.Duration
	mu     sync.Mutex
	last   time.Time
	banned atomic.Int64 // Unix 秒；> now 表示熔断中
	onBan  func(reason string)
}

func newDoubanClient(ci cookieInfo, gap time.Duration, proxy string, onBan func(string)) *doubanClient {
	tr := &http.Transport{Proxy: nil} // 豆瓣是国内站点，默认直连，不走宿主代理
	if proxy != "" {
		if u, err := url.Parse(proxy); err == nil && u.Scheme != "" {
			tr.Proxy = http.ProxyURL(u)
		}
	}
	return &doubanClient{
		hc:    &http.Client{Timeout: 30 * time.Second, Transport: tr},
		ci:    ci,
		gap:   gap,
		onBan: onBan,
	}
}

func (c *doubanClient) setBannedUntil(unix int64) {
	if unix > c.banned.Load() {
		c.banned.Store(unix)
	}
}

func (c *doubanClient) tripBan(reason string) {
	now := time.Now().Unix()
	old := c.banned.Load()
	until := time.Now().Add(banCooldown).Unix()
	if old >= now { // 已经在熔断中，不重复告警
		return
	}
	c.banned.Store(until)
	if c.onBan != nil {
		c.onBan(reason)
	}
}

// wait 限速 + 熔断检查。每次豆瓣请求前调用。
func (c *doubanClient) wait(ctx context.Context) error {
	if b := c.banned.Load(); b > time.Now().Unix() {
		return fmt.Errorf("%w（至 %s）", errBanned, time.Unix(b, 0).Format("01-02 15:04"))
	}
	c.mu.Lock()
	now := time.Now()
	earliest := c.last.Add(c.gap + time.Duration(time.Now().UnixNano()%1500)*time.Millisecond)
	c.last = now
	c.mu.Unlock()
	if d := time.Until(earliest); d > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
		}
	}
	return ctx.Err()
}

// checkBan 根据响应判断是否被风控。
func (c *doubanClient) checkBan(res *http.Response, body []byte) error {
	if res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusTooManyRequests {
		c.tripBan(fmt.Sprintf("豆瓣返回 %d", res.StatusCode))
		return errBanned
	}
	if res.Request != nil && res.Request.URL != nil && strings.Contains(res.Request.URL.Host, "sec.douban.com") {
		c.tripBan("豆瓣跳转到验证码页面")
		return errBanned
	}
	if strings.Contains(string(body), "有异常请求") {
		c.tripBan("豆瓣提示异常请求")
		return errBanned
	}
	return nil
}

func (c *doubanClient) do(ctx context.Context, method, u string, form url.Values, web bool) ([]byte, error) {
	if err := c.wait(ctx); err != nil {
		return nil, err
	}
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	if web {
		req.Header.Set("User-Agent", webUA)
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	} else {
		req.Header.Set("User-Agent", frodoUA)
	}
	req.Header.Set("Cookie", c.ci.Header)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	res, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("访问豆瓣失败：%w", err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if err := c.checkBan(res, b); err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("豆瓣返回 %d：%s", res.StatusCode, truncate(string(b), 200))
	}
	return b, nil
}

func (c *doubanClient) frodoURL(method, path string, q url.Values) string {
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	if q == nil {
		q = url.Values{}
	}
	q.Set("apikey", frodoAPIKey)
	q.Set("_ts", ts)
	q.Set("_sig", frodoSign(method, path, ts))
	return frodoBase + path + "?" + q.Encode()
}

// frodoErr 检查 frodo 业务错误码。
func frodoErr(code int, msg string) error {
	if code == 0 {
		return nil
	}
	return fmt.Errorf("豆瓣接口错误 %d：%s", code, msg)
}

// interestsRaw 拉一页原始列表（status 可空），不做状态兜底，供诊断。
func (c *doubanClient) interestsRaw(ctx context.Context, status string, start, count int) (*interestsPage, error) {
	path := "/api/v2/user/" + c.ci.UID + "/interests"
	q := url.Values{}
	q.Set("type", "movie")
	if status != "" {
		q.Set("status", status)
	}
	q.Set("start", strconv.Itoa(start))
	q.Set("count", strconv.Itoa(count))
	b, err := c.do(ctx, http.MethodGet, c.frodoURL(http.MethodGet, path, q), nil, false)
	if err != nil {
		return nil, err
	}
	var p interestsPage
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("解析豆瓣列表失败：%w", err)
	}
	if err := frodoErr(p.Code, p.Msg); err != nil {
		return nil, err
	}
	return &p, nil
}

// interests 拉一页标记列表。实测 frodo 忽略 status 参数，返回混合列表（按标记时间倒序），
// 条目自带 status：done=已看、mark=想看、do=在看。这里统一归一化。
func (c *doubanClient) interests(ctx context.Context, status string, start, count int) (*interestsPage, error) {
	p, err := c.interestsRaw(ctx, "", start, count)
	if err != nil {
		return nil, err
	}
	for i := range p.Interests {
		switch p.Interests[i].Status {
		case "mark", "wish":
			p.Interests[i].Status = "wish"
		case "collect", "done":
			p.Interests[i].Status = "done"
		}
	}
	return p, nil
}

// countInterests 遍历混合列表统计想看/已看数（测试 Cookie 用，最多 40 页保护）。
func (c *doubanClient) countInterests(ctx context.Context) (wish, done int, err error) {
	for start := 0; start < 40*interestPageSize; start += interestPageSize {
		p, e := c.interests(ctx, "", start, interestPageSize)
		if e != nil {
			return 0, 0, e
		}
		if len(p.Interests) == 0 {
			break
		}
		for _, in := range p.Interests {
			switch in.Status {
			case "wish":
				wish++
			case "done":
				done++
			}
		}
	}
	return wish, done, nil
}

// subjectImdb 从豆瓣条目网页提取 IMDb 号；"" 表示该条目没有 IMDb 号。
func (c *doubanClient) subjectImdb(ctx context.Context, id string) (string, error) {
	b, err := c.do(ctx, http.MethodGet, webBase+"/subject/"+id+"/", nil, true)
	if err != nil {
		return "", err
	}
	if m := reIMDbLn.FindSubmatch(b); m != nil {
		return string(m[1]), nil
	}
	if m := reIMDbTx.FindSubmatch(b); m != nil {
		return string(m[1]), nil
	}
	return "", nil
}

// markStatus 回写豆瓣标记（status: wish / done）。
func (c *doubanClient) markStatus(ctx context.Context, subjectID, status string) error {
	return c.markStatusKind(ctx, "movie", subjectID, status)
}

// markStatusKind 按类型（movie/tv）回写豆瓣标记。
func (c *doubanClient) markStatusKind(ctx context.Context, kind, subjectID, status string) error {
	path := "/api/v2/" + kind + "/" + subjectID + "/interests"
	form := url.Values{}
	form.Set("status", status)
	b, err := c.do(ctx, http.MethodPost, c.frodoURL(http.MethodPost, path, nil), form, false)
	if err != nil {
		return err
	}
	var r struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return fmt.Errorf("解析豆瓣回写返回失败：%w", err)
	}
	return frodoErr(r.Code, r.Msg)
}

// unmark 取消豆瓣标记。POST status=remove；剧集用 /tv/ 路径，电影用 /movie/。
// 先按 movie 试，遇到剧集（重定向/签名错）自动改 tv 重试。幂等。
func (c *doubanClient) unmark(ctx context.Context, subjectID string) error {
	err := c.unmarkKind(ctx, "movie", subjectID)
	if err == nil {
		return nil
	}
	// 剧集会被豆瓣转到 /tv/，movie 路径报签名错/400；换 tv 重试
	if strings.Contains(err.Error(), "996") || strings.Contains(err.Error(), "400") || strings.Contains(err.Error(), "tv") {
		return c.unmarkKind(ctx, "tv", subjectID)
	}
	return err
}

func (c *doubanClient) unmarkKind(ctx context.Context, kind, subjectID string) error {
	path := "/api/v2/" + kind + "/" + subjectID + "/interests"
	form := url.Values{}
	form.Set("status", "remove")
	b, err := c.do(ctx, http.MethodPost, c.frodoURL(http.MethodPost, path, nil), form, false)
	if err != nil {
		return err
	}
	var r struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return fmt.Errorf("解析豆瓣取消返回失败：%w", err)
	}
	return frodoErr(r.Code, r.Msg)
}

// suggest 豆瓣搜索建议（片名 → 候选条目）。
func (c *doubanClient) suggest(ctx context.Context, q string) ([]suggestItem, error) {
	b, err := c.do(ctx, http.MethodGet, webBase+"/j/subject_suggest?q="+url.QueryEscape(q), nil, true)
	if err != nil {
		return nil, err
	}
	var out []suggestItem
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("解析豆瓣搜索建议失败：%w", err)
	}
	return out, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
