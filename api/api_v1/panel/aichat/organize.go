package aichat

// 「帮我整理」（QA r2 #1：快捷操作 2/2 超时，从来没出过确认卡）。
// 原来让模型自己翻遍所有分组、再一口气写出几十条 move 的 JSON：Gemma 4 26B 在 Workers AI 上写不完就超时。
// 现在候选改动由服务端确定性算出（0 次模型调用），每类有上限，直接走 propose_changes 出确认卡（权限、校验、
// 确认流程与模型调用完全一样：访客没有 propose_changes，注册层就拦了）。

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// 每张整理卡的上限：卡片太长用户也看不过来，剩下的下次再整理
const (
	OrganizeMaxMoves   = 12
	OrganizeMaxDeletes = 8
	OrganizeMaxIcons   = 20
)

var (
	reOrganize      = regexp.MustCompile(`(整理|归类|归一下类|分一下类|重新分组|理一理|收拾|修好|补全|补齐|不完整)`)
	reOrganizeStrip = regexp.MustCompile(`(?i)(请|麻烦|帮我|帮忙|给我|你|能不能|可以|一下|下|把|我的|这个|面板|收藏夹|收藏|网站|站点|导航|书签|分组|人工智能|人工智慧|AI|组|全部|所有|吧|呢|啊|了|的|[，,。.!！?？\s])`)
)

// IsOrganizeIntent 只认“整理一下收藏/面板”这类整体请求；“把 X 整理到 Y”这种具体指令交给模型
func IsOrganizeIntent(text string) bool {
	t := NormalizeIntentText(text)
	// 「太乱了」这类模糊抱怨：在面板里说，意思就是想整理（出确认卡，不直接改）
	if matched, _ := regexp.MatchString(`^(太乱了|太乱|乱七八糟|太杂了|好乱|乱死了)[。！!]*$`, t); matched {
		return true
	}
	if runeLen(t) > 24 || !reOrganize.MatchString(t) || strings.Contains(t, "http") {
		return false
	}
	rest := reOrganize.ReplaceAllString(t, "")
	rest = reOrganizeStrip.ReplaceAllString(rest, "")
	if runeLen(rest) == 0 {
		return true
	}
	// 「科技组，不完整的修好」：任意分组名都算（此前只认人工智能组，换个组名就掉进模型）。
	// rest 是剥掉填充词后剩的组名；带「把…到/移」的是具体指令，不算整体整理。
	if strings.Contains(t, "到") || strings.Contains(t, "移") {
		return false
	}
	return strings.Contains(t, "组") && runeLen(rest) <= 8
}

// 这类分组是用户刻意按“用法”而不是“类别”放的，不把站从里面挪走
var reKeepGroup = regexp.MustCompile(`(?i)(常用|置顶|最爱|收藏夹|快捷|常去|日常|每日|favorite|pinned|quick|daily|home)`)

type organizeMove struct {
	item   Item
	to     int
	reason string
	score  float64
}

// PlanOrganize 算出整理建议（原始参数，交给 propose_changes 校验）。只看网站导航分组。
func PlanOrganize(d *PanelData, vecs map[int][]float64) (changes []any, stats map[string]int) {
	return planOrganize(d, vecs, nil)
}

// planOrganize keep 里的分组是用户点名要保留的专组：不从里面挪站，也不往里面塞站。
func planOrganize(d *PanelData, vecs map[int][]float64, keep map[int]bool) (changes []any, stats map[string]int) {
	stats = map[string]int{}
	navGroups := []Group{}
	for _, g := range d.Groups {
		if g.GroupType != "webpage" {
			navGroups = append(navGroups, g)
		}
	}
	// 1) 重复网址：每组留 id 最小的，其余建议删除
	h := d.ComputeHealth()
	dupDel := 0
	removed := map[int]bool{}
	for _, grp := range h.DuplicateGroups {
		sorted := append([]Item(nil), grp...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
		for _, it := range sorted[1:] {
			if dupDel >= OrganizeMaxDeletes {
				stats["dupMore"]++
				continue
			}
			changes = append(changes, map[string]any{"op": "delete", "item_id": float64(it.ID)})
			removed[it.ID] = true
			dupDel++
		}
	}
	stats["dup"] = dupDel

	// 2) 放错分组：先看域名词表（最强信号），再看向量（和别的组明显更像）
	topicGroup := map[string]int{} // 类别 → 名字就是这个类别的分组
	for _, g := range navGroups {
		if t := GroupTopic(g.Title); t != nil {
			if _, ok := topicGroup[t.Key]; !ok {
				topicGroup[t.Key] = g.ID
			}
		}
	}
	var moves []organizeMove
	moved := map[int]bool{}
	for _, it := range d.NavItems() {
		if removed[it.ID] || keep[it.GID] || reKeepGroup.MatchString(d.GroupNames[it.GID]) {
			continue
		}
		host := topicHost(it.URL)
		for _, t := range Topics {
			hit := false
			for _, hh := range t.Hosts {
				if HostMatch(host, hh) {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
			to, ok := topicGroup[t.Key]
			cur := GroupTopic(d.GroupNames[it.GID])
			if ok && !keep[to] && to != it.GID && (cur == nil || cur.Key != t.Key) {
				// 当前分组本身就是某个别的类别（如「AI」组里的 huggingface 也算开发）：只有分组名毫无类别含义时才挪
				if cur == nil {
					moves = append(moves, organizeMove{it, to, "域名属于「" + t.Key + "」", 2})
					moved[it.ID] = true
				}
			}
			break
		}
	}
	if len(vecs) > 0 {
		// 每组的向量中心（留一法：算某站时把它自己从中心里减掉）
		sums := map[int][]float64{}
		cnt := map[int]int{}
		for _, it := range d.NavItems() {
			v, ok := vecs[it.ID]
			if !ok {
				continue
			}
			s := sums[it.GID]
			if s == nil {
				s = make([]float64, len(v))
			}
			if len(s) != len(v) {
				continue
			}
			for i, x := range v {
				s[i] += x
			}
			sums[it.GID] = s
			cnt[it.GID]++
		}
		for _, it := range d.NavItems() {
			v, ok := vecs[it.ID]
			if !ok || removed[it.ID] || moved[it.ID] || keep[it.GID] || cnt[it.GID] < 3 || reKeepGroup.MatchString(d.GroupNames[it.GID]) {
				continue
			}
			own := make([]float64, len(v))
			for i := range v {
				own[i] = (sums[it.GID][i] - v[i]) / float64(cnt[it.GID]-1)
			}
			ownSim := Cosine(v, own)
			best, bestSim := 0, 0.0
			for gid, s := range sums {
				if gid == it.GID || cnt[gid] < 3 || len(s) != len(v) {
					continue
				}
				c := make([]float64, len(s))
				for i := range s {
					c[i] = s[i] / float64(cnt[gid])
				}
				if sim := Cosine(v, c); sim > bestSim {
					best, bestSim = gid, sim
				}
			}
			if best != 0 && !keep[best] && bestSim >= 0.55 && bestSim-ownSim >= 0.08 {
				moves = append(moves, organizeMove{it, best, "和「" + d.GroupNames[best] + "」里的站更像", bestSim - ownSim})
			}
		}
	}
	sort.SliceStable(moves, func(i, j int) bool { return moves[i].score > moves[j].score })
	if len(moves) > OrganizeMaxMoves {
		stats["moveMore"] = len(moves) - OrganizeMaxMoves
		moves = moves[:OrganizeMaxMoves]
	}
	for _, m := range moves {
		changes = append(changes, map[string]any{"op": "move", "item_id": float64(m.item.ID), "group_id": float64(m.to), "group_name": d.GroupNames[m.to]})
	}
	stats["move"] = len(moves)

	// 3) 缺描述：一条批量补描述
	if len(h.NoDescription) > 0 {
		changes = append(changes, map[string]any{"op": "batch_fill"})
		stats["noDesc"] = len(h.NoDescription)
	}

	// 4) 缺图标：逐个补（确认后前端抓 favicon，抓不到用文字图标）。
	// 受单卡上限约束：先到先得，剩下的下次整理（jin 2026-12-18：缺图标也要归到整理）。
	iconN := 0
	for _, it := range h.NoIcon {
		if removed[it.ID] {
			continue
		}
		if iconN >= OrganizeMaxIcons || len(changes) >= LimitMaxChanges {
			stats["iconMore"]++
			continue
		}
		changes = append(changes, map[string]any{"op": "fill_icon", "item_id": float64(it.ID)})
		iconN++
	}
	stats["noIcon"] = iconN
	return changes, stats
}

var reKeepCorrection = regexp.MustCompile(`(特意|专门|不要动|别动|别挪|不要挪|不要移|别移|保留|专组)`)

// ParseKeepGroupCorrection 「我特意开了一个谷歌专组，我平时用谷歌比较多」这类纠正：
// 用户点名某个已有分组是刻意保留的。认出来就服务端重算整理（该组不动），不交给模型续编——
// 2026-12-19 实测掉进模型后，它把 105 个缺描述站逐条列出、还编了不存在的 id 重复刷屏。
func ParseKeepGroupCorrection(d *PanelData, text string) (Group, bool) {
	t := NormalizeIntentText(text)
	if runeLen(t) > 60 || !reKeepCorrection.MatchString(t) {
		return Group{}, false
	}
	var hit *Group
	for i, g := range d.Groups {
		if g.GroupType == "webpage" || runeLen(strings.TrimSpace(g.Title)) < 2 {
			continue
		}
		if strings.Contains(t, g.Title+"组") || strings.Contains(t, g.Title+"专组") || strings.Contains(t, "「"+g.Title+"」") {

			if hit != nil && hit.ID != g.ID {
				return Group{}, false // 点名了两个组，不猜
			}
			hit = &d.Groups[i]
		}
	}
	if hit == nil {
		return Group{}, false
	}
	return *hit, true
}

// RunOrganize 服务端直出整理建议。返回给用户的回答；卡片在 t.Proposal 上。
func RunOrganize(t *ToolCtx) string { return runOrganize(t, nil, "") }

// RunOrganizeKeep 纠正后重算：keep 组不动，缺描述仍只是一条批量补描述，绝不逐条列站。
func RunOrganizeKeep(t *ToolCtx, keep Group) string {
	prefix := fmt.Sprintf("明白，「%s」是你特意留的专组，这组不动，也不往里塞站。按这个重新算了一遍：\n\n", keep.Title)
	return runOrganize(t, map[int]bool{keep.ID: true}, prefix)
}

func runOrganize(t *ToolCtx, keep map[int]bool, prefix string) string {
	if !t.Allowed["propose_changes"] {
		return "访客只能浏览和搜索，不能整理面板。登录后再让我整理吧。"
	}
	var vecs map[int][]float64
	if t.Search != nil {
		vecs = t.Search.CachedVectors()
	}
	changes, st := planOrganize(t.Data, vecs, keep)
	h := t.Data.ComputeHealth()
	if len(changes) == 0 {
		return prefix + fmt.Sprintf("看了一遍 %d 个网站导航站：没有重复网址，也没发现明显放错分组的站，描述和图标都齐了，暂时不用整理。", h.NavTotal)
	}
	res := RunTool(t, "propose_changes", toJSON(J{"summary": "整理收藏", "changes": changes}))
	if ok, _ := res["ok"].(bool); !ok {
		return "这次没整理出可执行的建议：" + str(res["error"])
	}
	var lines []string
	if t.Proposal != nil {
		mv, del, icons, fill := 0, 0, 0, false
		for _, c := range t.Proposal.Changes {
			switch c.Op {
			case "move":
				mv++
			case "delete":
				del++
			case "fill_icon":
				icons++
			case "batch_fill":
				fill = true
			}
		}
		if mv > 0 {
			l := fmt.Sprintf("- 移动 %d 个放错分组的站", mv)
			if st["moveMore"] > 0 {
				l += fmt.Sprintf("（还有 %d 个，确认后再说“整理”一次）", st["moveMore"])
			}
			lines = append(lines, l)
		}
		if del > 0 {
			l := fmt.Sprintf("- 删除 %d 个重复网址（每组保留最早那个，删除进回收站，30 天内可恢复）", del)
			if st["dupMore"] > 0 {
				l += fmt.Sprintf("，另有 %d 个重复下次再处理", st["dupMore"])
			}
			lines = append(lines, l)
		}
		if fill {
			lines = append(lines, fmt.Sprintf("- 给 %d 个缺描述的站批量补描述", st["noDesc"]))
		}
		if icons > 0 {
			l := fmt.Sprintf("- 给 %d 个缺图标的站补图标（抓网站图标，抓不到用文字图标）", icons)
			if st["iconMore"] > 0 {
				l += fmt.Sprintf("，另有 %d 个下次再整理", st["iconMore"])
			}
			lines = append(lines, l)
		}
	}
	return prefix + fmt.Sprintf("看了一遍 %d 个网站导航站，整理建议在下面的确认卡里，可以逐条取消，点确认才会执行：\n\n%s", h.NavTotal, strings.Join(lines, "\n"))
}

// GroupTopic 分组名属于哪个类别。比 TopicOf 严：只认类别名和 ≥2 字的类别词/别名
// （TopicOf 的单字别名会把「谷歌」认成音乐（含“歌”），整理时会误判）。
func GroupTopic(title string) *Topic {
	q := strings.ToLower(strings.TrimSpace(title))
	if q == "" {
		return nil
	}
	for i := range Topics {
		if wordHit(q, strings.ToLower(Topics[i].Key)) {
			return &Topics[i]
		}
	}
	for i := range Topics {
		for _, w := range Topics[i].Words {
			lw := strings.ToLower(w)
			if runeLen(lw) >= 2 && wordHit(q, lw) {
				return &Topics[i]
			}
		}
	}
	for _, a := range topicAliases {
		if runeLen(a[0]) >= 2 && wordHit(q, strings.ToLower(a[0])) {
			return findTopic(a[1])
		}
	}
	return nil
}
