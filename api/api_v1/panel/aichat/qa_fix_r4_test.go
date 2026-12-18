package aichat

import (
	"encoding/base64"
	"testing"
)

func TestR4CheckForeign(t *testing.T) {
	before := map[int]itemState{1: {10}, 2: {10}, 3: {11}}
	if err := checkForeign(before, map[int]itemState{1: {10}, 2: {10}, 3: {11}, 9: {10}}, map[int]bool{}, map[int]bool{9: true}); err != nil {
		t.Errorf("clean add flagged: %v", err)
	}
	if err := checkForeign(before, map[int]itemState{1: {12}, 2: {10}, 3: {11}}, map[int]bool{}, map[int]bool{}); err == nil {
		t.Errorf("foreign move not flagged")
	}
	if err := checkForeign(before, map[int]itemState{2: {10}, 3: {11}}, map[int]bool{}, map[int]bool{}); err == nil {
		t.Errorf("foreign delete not flagged")
	}
	if err := checkForeign(before, map[int]itemState{1: {11}, 2: {10}, 3: {11}}, map[int]bool{1: true}, map[int]bool{}); err != nil {
		t.Errorf("own move flagged")
	}
	if err := checkForeign(before, map[int]itemState{1: {10}, 2: {10}, 3: {11}, 8: {10}}, map[int]bool{}, map[int]bool{}); err == nil {
		t.Errorf("unexpected new row not flagged")
	}
}

func TestR4Intents(t *testing.T) {
	for _, s := range []string{"我的面板有几个站", "面板有多少个网站？", "有几个分组", "一共多少个站点呢"} {
		if !IsCountOnly(s) {
			t.Errorf("count: %q", s)
		}
	}
	for _, s := range []string{"人工智慧分组有几个网站，举三个", "有几个站需要翻墙"} {
		if IsCountOnly(s) {
			t.Errorf("not count: %q", s)
		}
	}
	if !AsksTextConfirm("你回一句“确认删除”我就执行") || !AsksTextConfirm("我现在没法弹出确认卡") || AsksTextConfirm("确认卡在下面，点确认才会执行") {
		t.Errorf("text confirm detection")
	}
	d := &PanelData{GroupNames: map[int]string{10: "谷歌", 11: "视频资讯"}, ItemByID: map[int]Item{}, WebpageGroupIDs: map[int]bool{}}
	d.Groups = []Group{{ID: 10, Title: "谷歌"}, {ID: 11, Title: "视频资讯"}}
	d.Items = []Item{{ID: 5, Title: "今日头条", GID: 11}, {ID: 1, Title: "Youtube", GID: 10}}
	for _, s := range []string{"删除今日头条", "帮我删掉《今日头条》", "把今日头条删了", "删除 今日头条、Youtube"} {
		if DirectWrite(d, s) == nil {
			t.Errorf("direct delete: %q", s)
		}
	}
	if a := DirectWrite(d, "把 Youtube 移到视频资讯分组"); a == nil {
		t.Errorf("direct move")
	}
	for _, s := range []string{"删除重复的站", "删除今日头条的文章", "删除所有没描述的站", "把 Youtube 移到不存在的组"} {
		if DirectWrite(d, s) != nil {
			t.Errorf("must go to model: %q", s)
		}
	}
}

func TestR4UnwrapNewsLink(t *testing.T) {
	in := "http://www.bing.com/news/apiclick.aspx?ref=FexRss&aid=&tid=abc&url=https%3a%2f%2fwww.thepaper.cn%2fnewsDetail_forward_1&c=1"
	if got := UnwrapNewsLink(in); got != "https://www.thepaper.cn/newsDetail_forward_1" {
		t.Errorf("got %s", got)
	}
	g := "https://news.google.com/rss/articles/CBMi?oc=5"
	if UnwrapNewsLink(g) != g {
		t.Errorf("google link must be kept")
	}
}

func TestR5DecodeGoogleNews(t *testing.T) {
	payload := append([]byte{0x08, 0x13, 0x22, 0x26}, []byte("https://www.thepaper.cn/newsDetail_123")...)
	payload = append(payload, 0xd2, 0x01, 0x00)
	id := base64.RawURLEncoding.EncodeToString(payload)
	if got := UnwrapNewsLink("https://news.google.com/rss/articles/" + id + "?oc=5"); got != "https://www.thepaper.cn/newsDetail_123" {
		t.Errorf("got %s", got)
	}
	opaque := "https://news.google.com/rss/articles/CBMiK0FVX3lxTE9wYXF1ZQ?oc=5"
	if UnwrapNewsLink(opaque) != opaque {
		t.Errorf("opaque link must be kept")
	}
}
