package panel

import "testing"

func TestFilterHitsByReply(t *testing.T) {
	hits := []aiChatHit{
		{ID: 1, Title: "IP纯净度", URL: "https://scamalytics.com/"},
		{ID: 2, Title: "Iconify", URL: "https://icon-sets.iconify.design/"},
		{ID: 3, Title: "娃娃工具", URL: "https://www.iamwawa.cn/"},
	}
	got := filterHitsByReply("推荐《娃娃工具》和 Iconify 两个站", hits)
	if len(got) != 2 || got[0].ID != 3 || got[1].ID != 2 {
		t.Fatalf("expected [3 2] in reply order, got %+v", got)
	}
	if got := filterHitsByReply("没有提到任何站", hits); len(got) != 0 {
		t.Fatalf("expected no cards, got %+v", got)
	}
}
