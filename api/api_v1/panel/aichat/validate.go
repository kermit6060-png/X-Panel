package aichat

// 校验层（对应 CF 版 validate.ts）：propose_changes 生成确认卡、确认时 claim 复核，都走这一个函数。

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

const (
	LimitMaxChanges = 30
	LimitMaxDeletes = 10
)

type ValidateCtx struct {
	Data  *PanelData
	Guest bool
	// 本轮是否读过外部内容（网页、搜索结果）。读过就不接受删除/移动/修改，防提示注入（QA r2 #2）。
	Tainted bool
	// 本轮用户原话：用来核对模型给的目标分组是不是用户点名的那个（QA r2 #3）
	UserText string
}

// TaintReason 被污染的一轮拒绝写操作时的统一原因（chat.go 据此提示用户）
const TaintReason = "本轮读取过外部网页或搜索结果，为防注入，删除/移动/修改不能在同一轮生成确认卡；请让用户单独再发一条消息说明要改什么"

// taintBlockedOps 被污染的一轮不接受的操作。add / create_group / batch_fill 仍可（添加前本来就要 inspect_url）
var taintBlockedOps = map[string]bool{"delete": true, "move": true, "edit": true, "fill_icon": true, "ignore_link": true}

var validOps = map[string]bool{"add": true, "delete": true, "move": true, "edit": true, "create_group": true, "batch_fill": true, "fill_icon": true, "ignore_link": true}

var reCtrl = regexp.MustCompile(`[\x00-\x1F\x7F]`)

func cleanText(v any, max int) string {
	s := reCtrl.ReplaceAllString(str(v), " ")
	s = strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
	return runeSlice(s, max)
}

// NormalizeChange 接受模型参数（snake_case）或已存储的 Change（camelCase）
func NormalizeChange(raw any) *Change {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	pick := func(keys ...string) any {
		for _, k := range keys {
			if v, ok := m[k]; ok && v != nil {
				return v
			}
		}
		return nil
	}
	// 兼容模型写错字段名（QA #4：文本工具调用里出现 type/item_id/new_title）
	op := strings.ToLower(str(pick("op", "type", "action", "operation")))
	if a, ok := opAliases[op]; ok {
		op = a
	}
	if !validOps[op] {
		return nil
	}
	c := &Change{Op: op, ItemID: num(pick("item_id", "itemId", "id")), GroupID: num(pick("group_id", "groupId", "target_group_id", "to_group_id"))}
	// 模型写的目标分组名（QA r2 #3：用它核对 group_id）。存储的 Change 里 groupName 是解析后的结果，claim 复核时不带
	if v := pick("group_name", "target_group", "to_group", "group"); v != nil {
		if _, isNum := v.(float64); !isNum {
			c.GroupName = cleanText(v, 40)
		}
	}
	if v := pick("item_name", "item_title", "site", "site_name", "target"); v != nil {
		if _, isNum := v.(float64); !isNum {
			c.ItemName = cleanText(v, 60)
		}
	}
	if v := pick("url", "new_url"); v != nil {
		c.URL = strp(cleanText(v, 2048))
	}
	if v := pick("title", "new_title", "name", "new_name"); v != nil {
		c.Title = strp(cleanText(v, 60))
	}
	if v := pick("description", "new_description", "desc"); v != nil {
		c.Description = strp(cleanText(v, 120))
	}
	return c
}

var opAliases = map[string]string{
	"rename": "edit", "update": "edit", "modify": "edit", "create": "add", "new": "add",
	"remove": "delete", "del": "delete", "add_group": "create_group", "new_group": "create_group",
}

// changeToMap 已存储的 Change 再走一遍校验（claim 复核用）
func changeToMap(c Change) map[string]any {
	m := map[string]any{"op": c.Op}
	if c.ItemID > 0 {
		m["itemId"] = float64(c.ItemID)
	}
	if c.GroupID > 0 {
		m["groupId"] = float64(c.GroupID)
	}
	if c.URL != nil {
		m["url"] = *c.URL
	}
	if c.Title != nil {
		m["title"] = *c.Title
	}
	if c.Description != nil {
		m["description"] = *c.Description
	}
	return m
}

func ValidateChanges(rawList any, ctx ValidateCtx) (accepted []Change, rejected []Rejected) {
	accepted, rejected = []Change{}, []Rejected{}
	if ctx.Guest {
		return accepted, []Rejected{{Index: -1, Reason: "访客不能修改面板"}}
	}
	list, _ := rawList.([]any)
	if len(list) == 0 {
		return accepted, []Rejected{{Index: -1, Reason: "changes 为空"}}
	}
	if len(list) > LimitMaxChanges {
		return accepted, []Rejected{{Index: -1, Reason: fmt.Sprintf("一次最多 %d 条修改", LimitMaxChanges)}}
	}
	d := ctx.Data
	urlsInBatch := map[string]bool{}
	touched := map[int]map[string]bool{}
	mark := func(id int, op string) {
		if touched[id] == nil {
			touched[id] = map[string]bool{}
		}
		touched[id][op] = true
	}
	newGroupNames := map[string]bool{}
	deletes := 0
	batchFill := false

	for index, raw := range list {
		reject := func(reason string) { rejected = append(rejected, Rejected{Index: index, Reason: reason}) }
		c := NormalizeChange(raw)
		if c == nil {
			reject("op 不合法")
			continue
		}
		var item Item
		hasItem := false
		if c.ItemID > 0 {
			item, hasItem = d.ItemByID[c.ItemID]
		}
		var snap *Snapshot
		if hasItem {
			snap = &Snapshot{Title: item.Title, URL: item.URL, Description: item.Description, GID: item.GID, GroupName: d.GroupNames[item.GID], IconJSON: item.IconJSON}
		}
		if c.Op == "delete" || c.Op == "move" || c.Op == "edit" || c.Op == "fill_icon" || c.Op == "ignore_link" {
			// v3.4：模型给的 item_id 不可信（弱模型会编 id）。有站名时以站名为准核对/修复 id。
			if fixed, why := repairItemID(d, c, item, hasItem); why != "" {
				reject(why)
				continue
			} else if fixed.ID != 0 {
				item, hasItem = fixed, true
				snap = &Snapshot{Title: item.Title, URL: item.URL, Description: item.Description, GID: item.GID, GroupName: d.GroupNames[item.GID], IconJSON: item.IconJSON}
			}
			if !hasItem {
				reject(fmt.Sprintf("找不到 id=%d 的站", c.ItemID))
				continue
			}
			// 同一个站：可以“改描述 + 移动”各一次（QA #5），但同一种操作两次、或和删除放一起仍然拒绝
			ops := touched[item.ID]
			if ops[c.Op] || ops["delete"] || (c.Op == "delete" && len(ops) > 0) {
				reject(fmt.Sprintf("《%s》在这批里出现了不止一次", item.Title))
				continue
			}
		}
		if ctx.Tainted && taintBlockedOps[c.Op] {
			reject(TaintReason)
			continue
		}
		switch c.Op {
		case "add":
			u, err := CheckPublicURL(deref(c.URL))
			if err != nil {
				reject("网址不可用：" + err.Error())
				continue
			}
			us := u.String()
			if ex, ok := d.FindByURL(us); ok {
				reject(fmt.Sprintf("已收藏：《%s》在「%s」", ex.Title, d.GroupNames[ex.GID]))
				continue
			}
			k := NormalizeURLForDup(us)
			if urlsInBatch[k] {
				reject("这批里重复添加了同一个网址")
				continue
			}
			gid, gerr := resolveTargetGroup(d, c, ctx.UserText, 0)
			if gerr != "" {
				reject(gerr)
				continue
			}
			c.GroupID = gid
			urlsInBatch[k] = true
			title := deref(c.Title)
			if title == "" {
				title = strings.TrimPrefix(u.Hostname(), "www.")
			}
			accepted = append(accepted, Change{Op: "add", URL: strp(us), Title: strp(title), Description: strp(deref(c.Description)), GroupID: c.GroupID, GroupName: d.GroupNames[c.GroupID]})
		case "delete":
			deletes++
			if deletes > LimitMaxDeletes {
				reject(fmt.Sprintf("一次最多删 %d 个", LimitMaxDeletes))
				continue
			}
			mark(item.ID, "delete")
			accepted = append(accepted, Change{Op: "delete", ItemID: item.ID, Title: strp(item.Title), Snapshot: snap})
		case "move":
			gid, gerr := resolveTargetGroup(d, c, ctx.UserText, item.GID)
			if gerr != "" {
				reject(gerr)
				continue
			}
			c.GroupID = gid
			if item.GID == c.GroupID {
				reject(fmt.Sprintf("《%s》已经在「%s」", item.Title, d.GroupNames[c.GroupID]))
				continue
			}
			mark(item.ID, "move")
			accepted = append(accepted, Change{Op: "move", ItemID: item.ID, Title: strp(item.Title), GroupID: c.GroupID, GroupName: d.GroupNames[c.GroupID], Snapshot: snap})
		case "edit":
			patch := Change{Op: "edit", ItemID: item.ID, Snapshot: snap}
			changed := false
			if t := deref(c.Title); t != "" && t != item.Title {
				patch.Title = strp(t)
				changed = true
			}
			if c.Description != nil && *c.Description != item.Description {
				patch.Description = strp(*c.Description)
				changed = true
			}
			if u := deref(c.URL); u != "" && u != item.URL {
				pu, err := CheckPublicURL(u)
				if err != nil {
					reject("网址不可用：" + err.Error())
					continue
				}
				if other, ok := d.FindByURL(pu.String()); ok && other.ID != item.ID {
					reject(fmt.Sprintf("新网址已被《%s》使用", other.Title))
					continue
				}
				patch.URL = strp(pu.String())
				changed = true
			}
			if !changed {
				reject("没有实际改动")
				continue
			}
			mark(item.ID, "edit")
			accepted = append(accepted, patch)
		case "create_group":
			t := cleanText(deref(c.Title), 20)
			if t == "" {
				reject("分组名为空")
				continue
			}
			exists := newGroupNames[t]
			for _, n := range d.GroupNames {
				if n == t {
					exists = true
				}
			}
			if exists {
				reject(fmt.Sprintf("分组「%s」已存在", t))
				continue
			}
			newGroupNames[t] = true
			accepted = append(accepted, Change{Op: "create_group", Title: strp(t)})
		case "fill_icon":
			if HasImageIcon(item) {
				reject(fmt.Sprintf("《%s》已经有图片图标", item.Title))
				continue
			}
			mark(item.ID, "fill_icon")
			accepted = append(accepted, Change{Op: "fill_icon", ItemID: item.ID, Title: strp(item.Title), Snapshot: snap})
		case "ignore_link":
			// 2026-12-20：用户确认能打开的站标记「忽略检测」（死链检测走服务器网络/代理，和用户浏览器不同）
			mark(item.ID, "ignore_link")
			accepted = append(accepted, Change{Op: "ignore_link", ItemID: item.ID, Title: strp(item.Title), Snapshot: snap})
		case "batch_fill":
			if batchFill {
				reject("批量补描述只需要一条")
				continue
			}
			batchFill = true
			accepted = append(accepted, Change{Op: "batch_fill"})
		}
	}
	return accepted, rejected
}

func DescribeChange(c Change) string {
	switch c.Op {
	case "add":
		return fmt.Sprintf("添加《%s》到「%s」", deref(c.Title), c.GroupName)
	case "delete":
		return fmt.Sprintf("删除《%s》", deref(c.Title))
	case "move":
		from := ""
		if c.Snapshot != nil {
			from = c.Snapshot.GroupName
		}
		return fmt.Sprintf("把《%s》从「%s」移到「%s」", deref(c.Title), from, c.GroupName)
	case "edit":
		var parts []string
		if deref(c.Title) != "" {
			parts = append(parts, "名称→"+deref(c.Title))
		}
		if deref(c.URL) != "" {
			parts = append(parts, "网址→"+deref(c.URL))
		}
		if c.Description != nil {
			if *c.Description == "" {
				parts = append(parts, "描述→（清空）")
			} else {
				parts = append(parts, "描述→"+*c.Description)
			}
		}
		t := ""
		if c.Snapshot != nil {
			t = c.Snapshot.Title
		}
		return fmt.Sprintf("修改《%s》：%s", t, strings.Join(parts, "，"))
	case "create_group":
		return fmt.Sprintf("新建分组「%s」", deref(c.Title))
	case "ignore_link":
		t := deref(c.Title)
		if t == "" && c.Snapshot != nil {
			t = c.Snapshot.Title
		}
		return fmt.Sprintf("把《%s》标记为「忽略检测」（以后不再算死链）", t)
	case "fill_icon":
		t := deref(c.Title)
		if t == "" && c.Snapshot != nil {
			t = c.Snapshot.Title
		}
		return fmt.Sprintf("给《%s》补图标", t)
	case "batch_fill":
		return "给缺描述的站批量补描述"
	}
	return c.Op
}

// groupByName 按名字找分组：先精确匹配，再忽略大小写/首尾空格。重名时返回 0（要求模型给 id 并由用户确认）。
func groupByName(d *PanelData, name string) (int, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, false
	}
	exact, fold := []int{}, []int{}
	for _, g := range d.Groups {
		if g.Title == name {
			exact = append(exact, g.ID)
		} else if strings.EqualFold(strings.TrimSpace(g.Title), name) {
			fold = append(fold, g.ID)
		}
	}
	if len(exact) == 1 {
		return exact[0], true
	}
	if len(exact) == 0 && len(fold) == 1 {
		return fold[0], true
	}
	if len(exact)+len(fold) > 1 {
		return 0, true
	}
	// v3.4：繁简、同义词、拼音、部分匹配、错一个字（人工智能 → 人工智慧）。唯一才算，多个候选按“重名”处理
	id, _, amb := ResolveGroup(d, name)
	if id != 0 {
		return id, true
	}
	return 0, amb
}

// groupsNamedIn 用户原话里点名的分组（按名字出现；短名被长名包含时只算长名，如「AI」与「AI 工具」）
func groupsNamedIn(d *PanelData, text string) map[int]bool {
	out := map[int]bool{}
	if strings.TrimSpace(text) == "" {
		return out
	}
	lower := strings.ToLower(text)
	simpText := alnumLower(text)
	canonText := CanonName(simpText)
	type hit struct {
		id   int
		name string
	}
	var hits []hit
	for _, g := range d.Groups {
		n := strings.ToLower(strings.TrimSpace(g.Title))
		if runeLen(n) == 0 {
			continue
		}
		if runeLen(n) == 1 && !strings.Contains(text, "「"+g.Title+"」") {
			continue // 单字分组名太容易误中
		}
		if strings.Contains(lower, n) {
			hits = append(hits, hit{g.ID, n})
			continue
		}
		// v3.4：繁简/同义词写法（用户说「人工智能」，分组叫「人工智慧」）
		if ct := CanonName(NormName(g.Title)); runeLen(ct) >= 2 && canonMentioned(canonText, simpText, ct) {
			hits = append(hits, hit{g.ID, ct})
		}
	}
	for _, h := range hits {
		covered := false
		for _, o := range hits {
			if o.id != h.id && len(o.name) > len(h.name) && strings.Contains(o.name, h.name) {
				covered = true
				break
			}
		}
		if !covered {
			out[h.id] = true
		}
	}
	return out
}

// resolveTargetGroup add/move 的目标分组（QA r2 #3：用户说加到「QA-Sec」，卡片却写「经济」）。
//  1. 模型给了分组名：按名字精确解析；与 group_id 冲突时，以用户原话里点名的那个为准，否则拒绝。
//  2. 只给了 group_id：用户原话里点名了分组、而这个 id 不在其中 → 拒绝（并告诉模型正确的 id）。
//  3. 都对得上才放行。fromGID = move 的原分组（用户原话里提到原分组不算点名目标）。
func resolveTargetGroup(d *PanelData, c *Change, userText string, fromGID int) (int, string) {
	named := groupsNamedIn(d, userText)
	delete(named, fromGID)
	_, idOK := d.GroupNames[c.GroupID]
	if c.GroupID != 0 && !idOK {
		c.GroupID = 0
	}
	if c.GroupName != "" {
		nid, dup := groupByName(d, c.GroupName)
		if nid == 0 {
			if dup {
				return 0, fmt.Sprintf("有多个分组叫「%s」，请用 group_id 指明是哪一个", c.GroupName)
			}
			if c.GroupID == 0 {
				return 0, fmt.Sprintf("分组「%s」不存在；要新建请先 create_group，或用 list_groups 确认分组名", c.GroupName)
			}
			// 名字对不上任何分组，但 id 有效：按 id 继续走下面的点名核对
		} else {
			if c.GroupID != 0 && c.GroupID != nid {
				if named[nid] && !named[c.GroupID] {
					return nid, "" // 分组名和用户原话一致，id 写错了：以名字为准
				}
				return 0, fmt.Sprintf("目标分组对不上：group_id=%d 是「%s」，group_name 是「%s」(id=%d)。请向用户确认放到哪个分组", c.GroupID, d.GroupNames[c.GroupID], d.GroupNames[nid], nid)
			}
			if len(named) > 0 && !named[nid] {
				return 0, fmt.Sprintf("目标分组对不上：用户说的是%s，这里写的是「%s」。请按用户说的分组重新提交", namedList(d, named), d.GroupNames[nid])
			}
			return nid, ""
		}
	}
	if c.GroupID == 0 {
		if len(named) == 1 {
			for id := range named {
				return id, "" // 模型没给目标分组，但用户点名了唯一一个
			}
		}
		return 0, "目标分组不存在，请先 list_groups 拿到正确的 group_id，并在 group_name 里写分组名"
	}
	if len(named) > 0 && !named[c.GroupID] {
		return 0, fmt.Sprintf("目标分组对不上：用户说的是%s，group_id=%d 却是「%s」。请按用户说的分组重新提交", namedList(d, named), c.GroupID, d.GroupNames[c.GroupID])
	}
	return c.GroupID, ""
}

func namedList(d *PanelData, named map[int]bool) string {
	var parts []string
	for _, g := range d.Groups {
		if named[g.ID] {
			parts = append(parts, fmt.Sprintf("「%s」(id=%d)", g.Title, g.ID))
		}
	}
	return strings.Join(parts, "或")
}

// alnumLower 繁转简、小写、只留字母数字（不去尾巴词，用于在整句里找分组名）
func alnumLower(s string) string {
	var b strings.Builder
	for _, r := range ToSimplified(strings.ToLower(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// canonMentioned 规范名 ct 是否在整句里被提到。纯英文规范名（如 ai）只认中文同义词写法，
// 避免「gmail」里的 ai 被当成点名了「AI」分组。
func canonMentioned(canonText, simpText, ct string) bool {
	if !isASCIIWord(ct) {
		return strings.Contains(canonText, ct)
	}
	for _, g := range fuzzySynonyms {
		if g[0] != ct {
			continue
		}
		for _, w := range g[1:] {
			if !isASCIIWord(w) && strings.Contains(simpText, w) {
				return true
			}
		}
	}
	return false
}

// repairItemID 核对模型给的 item_id 和站名（delete/move 的 title、或 item_name）。
// 返回 (修复后的站, "") / (Item{}, "") 不用修 / (_, 拒绝原因)。
//   - id 有效、站名对得上 → 不动
//   - id 有效、站名对不上：站名能唯一确定另一个站 → 改用那个站；否则拒绝（不让模型编的 id 删错站）
//   - id 无效（或没给）：站名能唯一确定 → 用它；多个候选 → 拒绝并列出候选；找不到 → 拒绝
func repairItemID(d *PanelData, c *Change, item Item, hasItem bool) (Item, string) {
	name := strings.TrimSpace(c.ItemName)
	if name == "" && (c.Op == "delete" || c.Op == "move") {
		name = strings.TrimSpace(deref(c.Title))
	}
	if name == "" {
		return Item{}, ""
	}
	if hasItem {
		// v3.4.1：错一个字不算“对得上”（「QA-R7-c」不能用来确认 id=QA-R7-a 的那个站）
		if sc, how := FuzzyScore(name, item.Title); sc >= FuzzyMinScore && how != "错一个字" && how != "拼音近似" {
			return Item{}, ""
		}
		if strings.EqualFold(searchHost(item.URL), strings.ToLower(name)) {
			return Item{}, ""
		}
	}
	it, ms, ok := ResolveItem(d, name)
	if ok && len(ms) > 0 && ms[0].Score >= ItemSureScore {
		return it, ""
	}
	if hasItem {
		return Item{}, fmt.Sprintf("id=%d 是《%s》，和站名「%s」对不上，没有执行", c.ItemID, item.Title, name)
	}
	if len(ms) > 1 {
		var names []string
		for i, m := range ms {
			if i >= 5 {
				break
			}
			names = append(names, "《"+m.Item.Title+"》")
		}
		return Item{}, fmt.Sprintf("有多个站像「%s」：%s，请说清楚是哪一个", name, strings.Join(names, "、"))
	}
	if len(ms) == 1 {
		return Item{}, fmt.Sprintf("没有叫「%s」的站，最接近的是《%s》，请确认", name, ms[0].Item.Title)
	}
	return Item{}, fmt.Sprintf("收藏里找不到「%s」", name)
}
