package aichat

import "testing"

func TestDirectFillIconAndLetterIcon(t *testing.T) {
	d := &PanelData{GroupNames: map[int]string{1: "常用网站"}, ItemByID: map[int]Item{}}
	it := Item{ID: 7, Title: "QA-测试站", URL: "https://example.com", GID: 1, IconJSON: `{"itemType":1,"text":"Qa"}`}
	d.Items = []Item{it}
	d.ItemByID[7] = it
	args := DirectWrite(d, "给 QA-测试站 补图标")
	if args == nil {
		t.Fatal("补图标应直出确认卡")
	}
	ch := args["changes"].([]any)
	if len(ch) != 1 || ch[0].(map[string]any)["op"] != "fill_icon" {
		t.Fatalf("changes=%v", ch)
	}
	if HasImageIcon(it) {
		t.Fatal("字母图标不算图片图标")
	}
	it.IconJSON = `{"itemType":2,"src":"/uploads/a.png"}`
	if !HasImageIcon(it) {
		t.Fatal("图片图标应识别")
	}
}
