package aichat

import "testing"

// 2026-12-18 四路自测：确定性意图层只认标准说法，换说法就掉进模型（模型慢=超时乱答）
func TestIntentNormalization(t *testing.T) {
	for _, s := range []string{"帮我整理一下收藏", "幫我整理一下收藏", "帮我正理一下收藏", "bang wo zhengli yixia", "help me 整理一下", "太乱了", "科技组，不完整的修好", "金融经济组，补全一下", "人工智能组，不完整 的修好"} {
		if !IsOrganizeIntent(s) {
			t.Errorf("want organize: %s", s)
		}
	}
	for _, s := range []string{"把微博整理到科技组", "整理一下我的思路"} {
		if IsOrganizeIntent(s) {
			t.Errorf("not organize: %s", s)
		}
	}
	for _, s := range []string{"查重", "帮我查重复的站", "有没有重复的站"} {
		if !IsDedupeIntent(s) {
			t.Errorf("want dedupe: %s", s)
		}
	}
	for _, s := range []string{"我有多少个站", "面板里有几个分组", "一共有多少个网站"} {
		if !IsCountOnly(s) {
			t.Errorf("want count: %s", s)
		}
	}
	if in := DetectIntent("人工智能组有哪些"); in == nil || in.Kind != "list" {
		t.Errorf("want list intent, got %+v", in)
	}
	if !IsHealthIntent("給我健康報告") {
		t.Error("want health (traditional)")
	}
}
