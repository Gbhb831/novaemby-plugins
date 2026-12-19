package main

import (
	"encoding/json"
	"testing"
)

// 签名向量由独立实现（Python hmac）算出，防止自证。
func TestFrodoSign(t *testing.T) {
	cases := []struct{ method, path, ts, want string }{
		{"GET", "/api/v2/movie/1292052", "1700000000", "6Jvrc63BOBqIRrQO5XdiGmUWg+4="},
		{"POST", "/api/v2/movie/1292052/interests", "1700000000", "t7sK8cYWl5oErTxAc4e7RfrXzMk="},
	}
	for _, c := range cases {
		if got := frodoSign(c.method, c.path, c.ts); got != c.want {
			t.Errorf("frodoSign(%s %s) = %s, want %s", c.method, c.path, got, c.want)
		}
	}
}

func TestParseDoubanCookie(t *testing.T) {
	cases := []struct {
		raw     string
		wantUID string
		wantErr bool
	}{
		{`123456789:abcDEF`, "123456789", false},
		{`"123456789:abcDEF"`, "123456789", false},
		{`bid=xyz; dbcl2="123456789:abcDEF"; ck=abcd`, "123456789", false},
		{`dbcl2=123456789:abcDEF; other=1`, "123456789", false},
		{`hello`, "", true},
		{"", "", true},
		{`12345:`, "", true},
	}
	for _, c := range cases {
		ci, err := parseDoubanCookie(c.raw)
		if c.wantErr {
			if err == nil {
				t.Errorf("parseDoubanCookie(%q) 应报错", c.raw)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseDoubanCookie(%q) 报错：%v", c.raw, err)
			continue
		}
		if ci.UID != c.wantUID {
			t.Errorf("parseDoubanCookie(%q) UID = %s, want %s", c.raw, ci.UID, c.wantUID)
		}
	}
	ci, _ := parseDoubanCookie(`bid=xyz; dbcl2="123456789:abcDEF"; ck=abcd`)
	if ci.Ck != "abcd" {
		t.Errorf("ck = %q, want abcd", ci.Ck)
	}
}

func TestIMDbExtract(t *testing.T) {
	cases := []struct{ html, want string }{
		{`<span class="pl">IMDb链接:</span> <a href="https://www.imdb.com/title/tt0111161/" target="_blank">tt0111161</a>`, "tt0111161"},
		{`<span class="pl">IMDb</span> tt0381061<br>`, "tt0381061"},
		{`<div>没有外部链接</div>`, ""},
	}
	for _, c := range cases {
		got := ""
		if m := reIMDbLn.FindSubmatch([]byte(c.html)); m != nil {
			got = string(m[1])
		} else if m := reIMDbTx.FindSubmatch([]byte(c.html)); m != nil {
			got = string(m[1])
		}
		if got != c.want {
			t.Errorf("IMDb extract(%q) = %q, want %q", c.html, got, c.want)
		}
	}
}

func TestFlexString(t *testing.T) {
	var s struct {
		ID   flexString `json:"id"`
		Year flexString `json:"year"`
	}
	if err := json.Unmarshal([]byte(`{"id":1292052,"year":"1994"}`), &s); err != nil {
		t.Fatal(err)
	}
	if s.ID != "1292052" || s.Year != "1994" {
		t.Errorf("flexString: id=%q year=%q", s.ID, s.Year)
	}
}
