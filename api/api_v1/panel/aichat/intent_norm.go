package aichat

import "strings"

// NormalizeIntentText 意图判断前的统一归一化（2026-12-18 四路自测发现：
// 确定性意图层只认标准说法，繁体/错别字/拼音/中英混输一律掉进模型，
// 模型一慢就超时乱答）。所有 Is*Intent 先过这里，再匹配。
// 只做无歧义的替换：繁→简、常见错别字、整句拼音、中英混输的英文填充词。
func NormalizeIntentText(s string) string {
	t := ToSimplified(strings.TrimSpace(s))
	t = strings.ToLower(t)
	// 整句/短语拼音（客人打拼音时整句都是拼音，逐词替换无歧义）
	py := []struct{ from, to string }{
		{"bang wo zhengli yixia", "帮我整理一下"}, {"bangwozhengliyixia", "帮我整理一下"},
		{"bang wo zhengli", "帮我整理"}, {"bangwozhengli", "帮我整理"},
		{"zhengli yixia", "整理一下"}, {"zhengliyixia", "整理一下"},
		{"zhengli", "整理"}, {"jiankang baogao", "健康报告"}, {"jiankangbaogao", "健康报告"},
		{"chachong", "查重"}, {"shanchu", "删除"},
	}
	for _, p := range py {
		t = strings.ReplaceAll(t, p.from, p.to)
	}
	// 中英混输的英文填充词
	for _, w := range []string{"help me", "please", "pls"} {
		t = strings.ReplaceAll(t, w, "帮我")
	}
	// 常见错别字（只换在面板语境里无歧义的）
	typos := []struct{ from, to string }{
		{"正理", "整理"}, {"整里", "整理"}, {"正里", "整理"},
		{"收臧", "收藏"}, {"收蔵", "收藏"}, {"导行", "导航"},
		{"删掉掉", "删掉"}, {"健糠", "健康"}, {"报靠", "报告"},
	}
	for _, p := range typos {
		t = strings.ReplaceAll(t, p.from, p.to)
	}
	return strings.TrimSpace(t)
}
