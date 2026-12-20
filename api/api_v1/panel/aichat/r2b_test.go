package aichat

import (
	"strings"
	"testing"
)

func TestWhichGroupAndStripIDs(t *testing.T) {
	d := &PanelData{GroupNames: map[int]string{7: "服务应用"}, ItemByID: map[int]Item{129: {ID: 129, Title: "QA-测试站", URL: "https://example.com", GID: 7, Description: "测试"}}}
	refs := []MetaSite{{ID: 129, Title: "QA-测试站"}}
	r, ok := AnswerWhichGroup("《QA-测试站》在哪个分组", refs, d)
	if !ok || !strings.Contains(r, "服务应用") || strings.Contains(r, "测试（") {
		t.Fatalf("r=%q ok=%v", r, ok)
	}
	if _, ok := AnswerWhichGroup("把《QA-测试站》移到哪个分组好", refs, d); ok {
		t.Fatal("写操作意图不应直答")
	}
	got := StripInternalIDs("对的。QA-测试站（#129）在「服务应用」分组（#7）。\n分组「服务应用」#7、「网络工具」#10\n[Waline](https://x.cc/#/ui)（#3）")
	if strings.Contains(got, "#129") || strings.Contains(got, "#7") || strings.Contains(got, "#10") || strings.Contains(got, "（#3）") || !strings.Contains(got, "https://x.cc/#/ui") {
		t.Fatalf("got=%q", got)
	}
}
