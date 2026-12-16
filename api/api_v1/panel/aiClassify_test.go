package panel

import (
	"sun-panel/models"
	"testing"
)

func TestParseClassifyResult(t *testing.T) {
	groups := []models.ItemIconGroup{
		{BaseModel: models.BaseModel{ID: 3}, Title: "开发工具"},
		{BaseModel: models.BaseModel{ID: 7}, Title: "AI 工具"},
	}

	res, ok := parseClassifyResult("```json\n{\"groupId\":3,\"groupTitle\":\"开发工具\",\"title\":\"GitHub\",\"description\":\"全球最大的代码托管与协作平台\"}\n```", groups)
	if !ok || res.GroupId != 3 || res.Title != "GitHub" || res.Description == "" {
		t.Fatalf("unexpected parse: ok=%v res=%+v", ok, res)
	}

	// AI 编造不存在的分组 id 时按名称兜底，名称也对不上则分组留空（不乱塞）
	res, ok = parseClassifyResult(`{"groupId":99,"groupTitle":"AI 工具","title":"X","description":"一句话描述在这里"}`, groups)
	if !ok || res.GroupId != 7 {
		t.Fatalf("expected name fallback to 7, got %+v", res)
	}
	res, ok = parseClassifyResult(`{"groupId":99,"groupTitle":"不存在的组","title":"X","description":"一句话描述在这里"}`, groups)
	if !ok || res.GroupId != 0 {
		t.Fatalf("expected empty group, got %+v", res)
	}

	if _, ok = parseClassifyResult("抱歉我无法归类", groups); ok {
		t.Fatal("non-JSON must fail")
	}
}
