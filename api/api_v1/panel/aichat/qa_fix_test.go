package aichat

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseTextToolCallLeak(t *testing.T) {
	content := "好的，我来准备。\nTOOL_CALL\nfunction=propose_changes\nparameter description: 删除 Github（服务应用分组），并把「百度」改名为 QA-renamed\noperations: [{\"type\":\"delete\",\"item_id\":59},{\"type\":\"rename\",\"item_id\":128,\"new_title\":\"QA-renamed\"}]"
	calls, rest := ParseTextToolCalls(content, map[string]bool{"propose_changes": true})
	if len(calls) != 1 || calls[0].Function.Name != "propose_changes" {
		t.Fatalf("calls=%v", calls)
	}
	if strings.Contains(rest, "TOOL_CALL") || rest != "好的，我来准备。" {
		t.Fatalf("rest=%q", rest)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(calls[0].Function.Arguments), &args); err != nil {
		t.Fatal(err)
	}
	ops, _ := args["operations"].([]any)
	if len(ops) != 2 || args["description"] == nil {
		t.Fatalf("args=%v", args)
	}
	c := NormalizeChange(ops[1])
	if c == nil || c.Op != "edit" || c.ItemID != 128 || deref(c.Title) != "QA-renamed" {
		t.Fatalf("normalize=%+v", c)
	}
}

func TestParseJSONToolCall(t *testing.T) {
	content := `<tool_call>{"name":"search_sites","arguments":{"query":"测速"}}</tool_call>`
	calls, rest := ParseTextToolCalls(content, map[string]bool{"search_sites": true})
	if len(calls) != 1 || rest != "" || !strings.Contains(calls[0].Function.Arguments, "测速") {
		t.Fatalf("calls=%v rest=%q", calls, rest)
	}
	// 不认识的工具：不执行，也不把调用文本给用户
	calls, rest = ParseTextToolCalls("前言\nTOOL_CALL\nfunction=rm_rf", map[string]bool{"search_sites": true})
	if calls != nil || rest != "前言" {
		t.Fatalf("calls=%v rest=%q", calls, rest)
	}
}

func TestStreamGuard(t *testing.T) {
	var got strings.Builder
	g := NewStreamGuard(func(s string) { got.WriteString(s) })
	for _, p := range []string{"你好，这是", "正常回答。", "TOOL_", "CALL\nfunction=x", "更多"} {
		g.Write(p)
	}
	g.Flush()
	if got.String() != "你好，这是正常回答。" || !g.Blocked() {
		t.Fatalf("got=%q", got.String())
	}
	got.Reset()
	g = NewStreamGuard(func(s string) { got.WriteString(s) })
	g.Write("纯文本回答，没有调用。很长很长很长很长很长很长很长很长")
	g.Flush()
	if got.String() != "纯文本回答，没有调用。很长很长很长很长很长很长很长很长" || g.Blocked() {
		t.Fatalf("got=%q", got.String())
	}
}

func qaData() *PanelData {
	d := &PanelData{ItemByID: map[int]Item{}, GroupNames: map[int]string{1: "A", 2: "B"}}
	it := Item{ID: 10, Title: "S", URL: "https://s.example.com", Description: "d", GID: 1}
	d.Items = append(d.Items, it)
	d.ItemByID[10] = it
	return d
}

func TestValidateEditPlusMove(t *testing.T) {
	raw := []any{
		map[string]any{"op": "edit", "item_id": float64(10), "description": "new"},
		map[string]any{"op": "move", "item_id": float64(10), "group_id": float64(2)},
	}
	acc, rej := ValidateChanges(raw, ValidateCtx{Data: qaData()})
	if len(acc) != 2 || len(rej) != 0 {
		t.Fatalf("acc=%v rej=%v", acc, rej)
	}
	raw = append(raw, map[string]any{"op": "delete", "item_id": float64(10)})
	acc, rej = ValidateChanges(raw, ValidateCtx{Data: qaData()})
	if len(acc) != 2 || len(rej) != 1 {
		t.Fatalf("delete after edit should be rejected: acc=%v rej=%v", acc, rej)
	}
}

func TestCompleteEdit(t *testing.T) {
	d := qaData()
	c := completeEdit(Change{Op: "edit", ItemID: 10, Title: strp("S2")}, d)
	if deref(c.Title) != "S2" || deref(c.URL) != "https://s.example.com" || deref(c.Description) != "d" || c.GroupID != 1 {
		t.Fatalf("%+v", c)
	}
}
