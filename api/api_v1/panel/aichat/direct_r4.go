package aichat

// QA r4：几类简单指令由服务端直接处理，不交给模型。
//
//   - D-9a「删除今日头条」：模型回了“我现在没法弹出确认卡，你回一句‘确认删除’我就执行”，没有出卡。
//     写操作只能走确认卡，文字“确认删除”永远不会执行任何改动。现在「删除/删掉/移除 X」「把 X 移到 Y」
//     在站名、分组名都能唯一对上时，服务端直接生成确认卡（0 次模型调用）；对不上的仍交给模型。
//     模型回答里如果出现“回一句确认 / 没法弹出确认卡”这类话又没有出卡，按“幻觉确认卡”同样处理：
//     只给 propose_changes 再要一次，仍没有就删掉那句并明确告诉用户没有卡、面板没改。
//   - D3「我的面板有几个站」：模型把不存在的「网页」分组也算进来（说 2 个分组却列了 3 个）。
//     纯计数问题服务端按统一口径直出。

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	reDirectDelete  = regexp.MustCompile(`^(?:请|麻烦)?(?:帮我|给我)?(?:把)?(?:删除|删掉|删了|移除|去掉)(?:一下)?\s*(.+?)$`)
	reDirectDelete2 = regexp.MustCompile(`^(?:请|麻烦)?(?:帮我|给我)?把\s*(.+?)\s*(?:删除|删掉|删了|移除|去掉)(?:吧|掉)?$`)
	// v3.5 #16：「《X》删掉」「Netflix 删了吧」（指代解析后、或直接说站名）
	reDirectDelete3  = regexp.MustCompile(`^(.+?)\s*(?:删除|删掉|删了|移除|去掉)(?:吧|掉|了)?$`)
	reDirectFillIcon = regexp.MustCompile(`^(?:请|麻烦)?(?:帮我|给我)?(?:给|帮|替)?\s*(.+?)\s*(?:补|加|配|抓|获取|换)(?:个|一下|上|一个)?(?:网站|站点)?图标(?:吧)?$`)
	reDirectMove     = regexp.MustCompile(`^(?:请|麻烦)?(?:帮我|给我)?(?:把)?\s*(.+?)\s*(?:移到|移动到|挪到|放到|转到|移去)\s*(.+?)$`)
	reNameSplit      = regexp.MustCompile(`\s*[、，,；;]\s*|\s+和\s+|\s+以及\s+`)
	reTrailPunct     = regexp.MustCompile(`[。！!？?\s]+$`)
	reNameQuotes     = regexp.MustCompile(`^[《「“"'『【]+|[》」”"'』】]+$`)
	reTailWords      = regexp.MustCompile(`(?:这个站|这些站|这个网站|这些网站|这几个站|网站|站点|吧|掉|一下|都|全都|也|给我|帮我)+$`)
	reGroupTail      = regexp.MustCompile(`(?:分组|组)?(?:里|里面|中|去|下)?(?:吧)?$`)
	// 批量/条件类删除交给模型（重复、死链、没描述、全部…）
	reBulkWords   = regexp.MustCompile(`重复|死链|打不开|失效|全部|所有|没有描述|没描述|没图标|整个`)
	reGroupDelete = regexp.MustCompile(`分组$|这个分组|这个组$`)

	reCountOnly = regexp.MustCompile(`^(?:我|我的|这个|你的)?(?:面板|收藏|导航|首页)?(?:里|上|中)?(?:现在|目前)?(?:一共|总共|共)?(?:有)?(?:几|多少)个?(?:网站|站点|站|分组|组)(?:和(?:几|多少)个?(?:网站|站点|站|分组|组))?(?:呀|啊|呢|吗)?$`)

	reTextConfirm = regexp.MustCompile(`(回|回复|回一句|说一声|说一句|打|输入|发)[^。！\n]{0,8}[「“"']?确认(删除|执行|移动|修改|添加)?|(没法|无法|不能)[^。！\n]{0,6}(弹出|生成|出)[^。！\n]{0,4}确认卡`)
)

func cleanName(s string) string {
	s = strings.TrimSpace(s)
	s = reTrailPunct.ReplaceAllString(s, "")
	s = reTailWords.ReplaceAllString(s, "")
	s = reNameQuotes.ReplaceAllString(strings.TrimSpace(s), "")
	return strings.TrimSpace(s)
}

// findItemByName 按站名精确匹配（忽略大小写和首尾空白）；网站导航优先，唯一才算
func findItemByName(d *PanelData, name string) (Item, bool) {
	if name == "" {
		return Item{}, false
	}
	var nav, all []Item
	for _, it := range d.Items {
		if strings.EqualFold(strings.TrimSpace(it.Title), name) {
			all = append(all, it)
			if !d.WebpageGroupIDs[it.GID] {
				nav = append(nav, it)
			}
		}
	}
	if len(nav) == 1 {
		return nav[0], true
	}
	if len(nav) == 0 && len(all) == 1 {
		return all[0], true
	}
	if len(all) > 1 {
		return Item{}, false
	}
	// v3.4：繁简/大小写/拼音/域名/别名（b站 → Bilibili）。部分匹配、错别字不在这里用：删除要求名字确定
	if it, ms, ok := ResolveItem(d, name); ok && len(ms) > 0 && ms[0].Score >= ItemSureScore {
		return it, true
	}
	return Item{}, false
}

// ItemSureScore 站名解析“确定”的分数线（拼音、繁简、域名、别名；不含部分匹配和错别字）
const ItemSureScore = 85

// DirectWrite 简单的删除/移动指令：站名、分组名都能唯一对上时，返回要交给 propose_changes 的参数；否则 nil（交给模型）
func DirectWrite(d *PanelData, text string) map[string]any {
	args, _, ask := directWrite(d, text)
	if ask != "" {
		return nil
	}
	return args
}

// directWrite 同 DirectWrite；note = 分组名是按近似理解的说明，ask = 分组有多个近似候选时要问用户的话（不出卡）
func directWrite(d *PanelData, text string) (map[string]any, string, string) {
	t := strings.TrimSpace(reTrailPunct.ReplaceAllString(NormalizeIntentText(text), ""))
	if t == "" || runeLen(t) > 80 || strings.ContainsAny(t, "\n") || reBulkWords.MatchString(t) {
		return nil, "", ""
	}
	// 「给 X 补图标」：直出确认卡，执行时走手动获取图标的流程，抓不到标 ✗
	if m := reDirectFillIcon.FindStringSubmatch(t); m != nil {
		var changes []any
		for _, n := range reNameSplit.Split(m[1], -1) {
			name := cleanName(n)
			it, ok := findItemByName(d, name)
			if !ok {
				// 2026-12-21 实测：对不上就交给模型，模型把「QA-测试站」当成了《Iconify》出卡。直接说没找到/像哪几个，不出卡
				if name == "" || runeLen(name) > 24 || reRefSingular.MatchString(name) || reRefPlural.MatchString(name) || reRefOrdinal.MatchString(name) {
					return nil, "", ""
				}
				if _, ms, _ := ResolveItem(d, name); len(ms) > 0 {
					var ns []string
					for i, mm := range ms {
						if i >= 4 {
							break
						}
						ns = append(ns, "《"+mm.Item.Title+"》")
					}
					return nil, "", "名字对不上：「" + name + "」像是 " + strings.Join(ns, "、") + "。说清楚是哪一个我再出补图标的卡。面板没有改动。"
				}
				return nil, "", "收藏里没有「" + name + "」这个站，没法补图标。面板没有改动。"
			}
			changes = append(changes, map[string]any{"op": "fill_icon", "item_id": float64(it.ID)})
		}
		if len(changes) == 0 {
			return nil, "", ""
		}
		return map[string]any{"summary": "补图标", "changes": changes}, "", ""
	}
	if m := reDirectMove.FindStringSubmatch(t); m != nil {
		names := reNameSplit.Split(m[1], -1)
		var items []Item
		for _, n := range names {
			it, ok := findItemByName(d, cleanName(n))
			if !ok {
				return nil, "", ""
			}
			items = append(items, it)
		}
		gname := cleanName(reGroupTail.ReplaceAllString(strings.TrimSpace(m[2]), ""))
		gid, note, ask := ResolveGroupForWrite(d, gname)
		if ask != "" {
			return nil, "", ask
		}
		if gid == 0 {
			return nil, "", ""
		}
		var changes []any
		for _, it := range items {
			changes = append(changes, map[string]any{"op": "move", "item_id": float64(it.ID), "group_id": float64(gid), "group_name": d.GroupNames[gid]})
		}
		if len(changes) == 0 {
			return nil, "", ""
		}
		return map[string]any{"summary": "移动到「" + d.GroupNames[gid] + "」", "changes": changes}, note, ""
	}
	if reGroupDelete.MatchString(t) {
		return nil, "", "" // 删分组交给模型
	}
	var raw string
	if m := reDirectDelete2.FindStringSubmatch(t); m != nil {
		raw = m[1]
	} else if m := reDirectDelete.FindStringSubmatch(t); m != nil {
		raw = m[1]
	} else if m := reDirectDelete3.FindStringSubmatch(t); m != nil {
		raw = strings.TrimPrefix(strings.TrimSpace(m[1]), "把")
	} else {
		return nil, "", ""
	}
	var changes []any
	for _, n := range reNameSplit.Split(raw, -1) {
		it, ok := findItemByName(d, cleanName(n))
		if !ok {
			return nil, "", ""
		}
		changes = append(changes, map[string]any{"op": "delete", "item_id": float64(it.ID)})
	}
	if len(changes) == 0 || len(changes) > LimitMaxDeletes {
		return nil, "", ""
	}
	return map[string]any{"summary": "删除网站", "changes": changes}, "", ""
}

// reGenericDel 「删掉一些没用的」「删除不常用的站」：说的是一类站，不是站名
var reGenericDel = regexp.MustCompile(`一些|几个|没用|不用|不常用|这类|那类|旧的|过期|广告|多余|无效|垃圾|不要的|的$|的站`)

var reNameSplitLoose = regexp.MustCompile(`\s*(?:[、，,；;]|以及|和|及|与)\s*`)

// NotFoundDelete 「删除 X」X 在收藏里对不上任何站、也没有近似的：服务端直接说找不到（不交给模型去猜一个删）。
// 有近似但不确定的（错一个字、部分匹配）列出来问；ok=false 表示不是简单删除句，交给后面处理。
func NotFoundDelete(d *PanelData, text string) (string, bool) {
	t := strings.TrimSpace(reTrailPunct.ReplaceAllString(NormalizeIntentText(text), ""))
	if t == "" || runeLen(t) > 40 || reBulkWords.MatchString(t) || reGroupDelete.MatchString(t) || strings.Contains(t, "《") {
		return "", false
	}
	var raw string
	if m := reDirectDelete2.FindStringSubmatch(t); m != nil {
		raw = m[1]
	} else if m := reDirectDelete.FindStringSubmatch(t); m != nil {
		raw = m[1]
	} else {
		return "", false
	}
	// 宽松再拆一次（「Netflix 和抖音」没空格）：都能对上就不是“找不到”，交给后面（模型）处理
	allOK := true
	for _, n := range reNameSplitLoose.Split(raw, -1) {
		if _, ok := findItemByName(d, cleanName(n)); !ok {
			allOK = false
			break
		}
	}
	if allOK {
		return "", false
	}
	var miss, guess []string
	for _, n := range reNameSplit.Split(raw, -1) {
		name := cleanName(n)
		if name == "" || runeLen(name) > 24 || reGenericDel.MatchString(name) || reRefOrdinal.MatchString(name) || reRefSingular.MatchString(name) || reRefPlural.MatchString(name) {
			return "", false // 指代交给后面
		}
		if _, ok := findItemByName(d, name); ok {
			continue
		}
		_, ms, _ := ResolveItem(d, name)
		if len(ms) == 0 {
			miss = append(miss, "「"+name+"」")
			continue
		}
		var ns []string
		for i, m := range ms {
			if i >= 4 {
				break
			}
			ns = append(ns, "《"+m.Item.Title+"》")
		}
		guess = append(guess, "「"+name+"」像是 "+strings.Join(ns, "、"))
	}
	if len(miss) == 0 && len(guess) == 0 {
		return "", false
	}
	var parts []string
	if len(miss) > 0 {
		parts = append(parts, "收藏里没有 "+strings.Join(miss, "、")+" 这个站")
	}
	if len(guess) > 0 {
		parts = append(parts, "名字对不上："+strings.Join(guess, "；")+"。说清楚是哪一个我再出卡")
	}
	return strings.Join(parts, "；") + "。面板没有改动。", true
}

// RunDirectWrite 生成确认卡并返回给用户的话；ok=false 表示没处理（交给模型）
func RunDirectWrite(t *ToolCtx, text string) (string, bool) {
	args, note, ask := directWrite(t.Data, text)
	if (args != nil || ask != "") && (t.Guest || !t.Allowed["propose_changes"]) {
		return "你是访客，改不了面板里的站。登录面板主人的账号后才能修改。", true
	}
	if ask != "" {
		return ask, true
	}
	if args == nil {
		if t.Guest || !t.Allowed["propose_changes"] {
			return "", false
		}
		return NotFoundDelete(t.Data, text)
	}
	res := RunTool(t, "propose_changes", toJSON(args))
	if ok, _ := res["ok"].(bool); !ok || t.Proposal == nil {
		return "这次没能生成确认卡：" + strings.TrimPrefix(str(res["error"]), "没有可执行的修改：") + "。面板没有任何改动。", true
	}
	var lines []string
	hasDelete := false
	for _, c := range t.Proposal.Changes {
		lines = append(lines, "- "+DescribeChange(c))
		if c.Op == "delete" {
			hasDelete = true
		}
	}
	tail := "点确认才会执行。"
	if hasDelete {
		tail = "删除的站进回收站，30 天内可恢复；点确认才会执行。"
	}
	if note != "" {
		tail = note + "\n\n" + tail
	}
	return "确认卡在下面，可以逐条取消：\n\n" + strings.Join(lines, "\n") + "\n\n" + tail, true
}

// IsCountOnly 纯计数问题（“我的面板有几个站”）
func IsCountOnly(text string) bool {
	t := strings.TrimSpace(reTrailPunct.ReplaceAllString(strings.TrimSpace(text), ""))
	t = strings.ReplaceAll(t, " ", "")
	return t != "" && reCountOnly.MatchString(t)
}

// RenderCount 统一口径的计数回答：只列真实存在的分组
func RenderCount(d *PanelData, guest bool) string {
	ns := d.NavStats()
	var parts []string
	for _, g := range d.Groups {
		if g.GroupType == "webpage" {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s %d", g.Title, d.CountInGroup(g.ID)))
	}
	scope := "面板现在"
	if guest {
		scope = "公开分组里"
	}
	out := fmt.Sprintf("%s共 %d 个网站、%d 个分组", scope, ns.Sites, ns.Groups)
	if len(parts) > 0 {
		out += "：" + strings.Join(parts, "、")
	}
	out += "。"
	if ns.Bookmarks > 0 && !guest {
		out += fmt.Sprintf("另有 %d 个网页收藏（%d 个收藏分组），不算在网站里。", ns.Bookmarks, ns.BookmarkGroups)
	}
	return out
}

// AsksTextConfirm 回答里让用户“回一句确认”或说“没法弹出确认卡”
func AsksTextConfirm(reply string) bool {
	return reTextConfirm.MatchString(reply)
}

// StripTextConfirm 去掉让用户文字确认的句子
func StripTextConfirm(reply string) string {
	var b strings.Builder
	for _, line := range strings.Split(reply, "\n") {
		kept := ""
		for _, sn := range reSentence.FindAllString(line, -1) {
			if !reTextConfirm.MatchString(sn) {
				kept += sn
			}
		}
		if strings.TrimSpace(kept) == "" && strings.TrimSpace(line) != "" {
			continue
		}
		b.WriteString(kept)
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}
