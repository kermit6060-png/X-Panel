package aichat

// v3.5 写操作的确定性处理（模型慢/超时也能用）：
//   - 「添加 NAME URL 到 GROUP」单站添加：分组对上直接出卡；没说分组就问（记在会话里，下一句回分组名即可）
//   - 网址已收藏、名字不同：不再默认出“移动”卡，先问用户：移过去 / 把原来那个改名 / 算了
//   - 「给 X 补描述：TEXT」「把 X 的描述改成 TEXT」→ 修改卡；「补描述」→ 批量补描述卡
//   - 「刚才那个删掉」：指代由服务端解析，直接出删除卡；指代不唯一时列出候选让用户选
//   - 确认后：新站的标题/描述由服务端后台补抓（不阻塞确认，每站有超时）

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"sun-panel/models"

	"gorm.io/gorm"
)

// ---------------- 单站添加 ----------------

var (
	reAddTailJunk = regexp.MustCompile(`^[\s。！!，,；;]*$`)
	reAddTitleFix = regexp.MustCompile(`^(?:名字叫|名字是|叫做|叫|名为|标题)\s*`)
)

// AddOne 解析出来的单站添加
type AddOne struct {
	Title, URL, Group string
}

// ParseAddOne 「添加 NAME URL 到 GROUP」「NAME URL 加到 GROUP」「把 URL 加到 GROUP」「添加 URL」
func ParseAddOne(text string) (AddOne, bool) {
	t := strings.TrimSpace(text)
	if !reAddVerb.MatchString(t) || runeLen(t) > 300 {
		return AddOne{}, false
	}
	locs := reURLInMsg.FindAllStringIndex(t, -1)
	if len(locs) != 1 {
		return AddOne{}, false
	}
	u := strings.TrimRight(t[locs[0][0]:locs[0][1]], ".。")
	before := t[:locs[0][0]]
	after := t[locs[0][1]:]
	group := ""
	if m := reAddGroup.FindStringSubmatchIndex(after); m != nil {
		group = strings.TrimSpace(after[m[2]:m[3]])
		after = after[:m[0]]
	}
	// 网址后面还有别的要求（“名字叫…”“描述写…”）交给模型
	if !reAddTailJunk.MatchString(after) {
		return AddOne{}, false
	}
	title := strings.TrimSpace(reAddLead.ReplaceAllString(strings.TrimSpace(before), ""))
	title = reAddTitleFix.ReplaceAllString(title, "")
	title = strings.Trim(title, " 、，,；;：:和及与「」“”\"《》()（）")
	if runeLen(title) > 30 || strings.Contains(title, "http") || reWriteIntent.MatchString(title) {
		title = ""
	}
	if strings.HasPrefix(group, "http") {
		group = ""
	}
	return AddOne{Title: title, URL: u, Group: group}, true
}

// directResult 直出处理的结果：回复 + 要写进本轮 meta 的待办
type directResult struct {
	Reply      string
	PendingDup *PendingDup
	PendingAdd *PendingAdd
}

func groupChoices(d *PanelData) string {
	var names []string
	for _, g := range d.Groups {
		if g.GroupType == "webpage" {
			continue
		}
		names = append(names, "「"+g.Title+"」")
	}
	if len(names) > 12 {
		names = append(names[:12], "…")
	}
	return strings.Join(names, "、")
}

// proposeOne 出一张卡（权限、校验与模型调用完全一样）
func proposeOne(t *ToolCtx, summary string, changes []any) (string, bool) {
	res := RunTool(t, "propose_changes", toJSON(J{"summary": summary, "changes": changes}))
	if ok, _ := res["ok"].(bool); !ok || t.Proposal == nil {
		return "这次没能生成确认卡：" + strings.TrimPrefix(str(res["error"]), "没有可执行的修改：") + "。面板没有任何改动。", false
	}
	var lines []string
	for _, c := range t.Proposal.Changes {
		lines = append(lines, "- "+DescribeChange(c))
	}
	return "确认卡在下面，点确认才会执行：\n\n" + strings.Join(lines, "\n"), true
}

// RunDirectAddOne 单站添加。ok=false 表示不是这种说法（交给后面的逻辑）。
func RunDirectAddOne(t *ToolCtx, text string) (directResult, bool) {
	a, ok := ParseAddOne(text)
	if !ok {
		return directResult{}, false
	}
	if t.Guest || !t.Allowed["propose_changes"] {
		return directResult{Reply: "你是访客，不能往面板里加站。登录后才能添加。"}, true
	}
	d := t.Data
	if _, err := CheckPublicURL(a.URL); err != nil {
		return directResult{Reply: "这个网址不能添加：" + err.Error() + "。面板没有任何改动。"}, true
	}
	gid := 0
	if a.Group != "" {
		gid, _ = groupByName(d, a.Group)
	}
	// 网址已经收藏过：先问，不默认出“移动”卡（v3.5 #20）
	if ex, dup := d.FindByURL(a.URL); dup {
		pd := &PendingDup{ItemID: ex.ID, URL: a.URL, NewTitle: a.Title, TargetGroup: gid}
		where := fmt.Sprintf("《%s》，在「%s」", displayTitle(ex.Title, ex.URL), d.GroupNames[ex.GID])
		var opts []string
		if gid != 0 && gid != ex.GID {
			opts = append(opts, fmt.Sprintf("把它移到「%s」——说「移过去」", d.GroupNames[gid]))
		}
		if a.Title != "" && !strings.EqualFold(strings.TrimSpace(a.Title), strings.TrimSpace(ex.Title)) {
			opts = append(opts, fmt.Sprintf("把原来那个改名为「%s」——说「改名」", a.Title))
		}
		if len(opts) == 0 {
			return directResult{Reply: "这个网址已经收藏过了：" + where + "。面板里同一个网址只存一份，这次没有改动。"}, true
		}
		var lines []string
		for i, o := range opts {
			lines = append(lines, fmt.Sprintf("%d. %s", i+1, o))
		}
		lines = append(lines, fmt.Sprintf("%d. 不用改——说「算了」", len(opts)+1))
		return directResult{Reply: "这个网址已经收藏过了，叫" + where + "。面板里同一个网址只存一份（不能用新名字再加一个），你想：\n\n" + strings.Join(lines, "\n") + "\n\n面板现在没有任何改动。", PendingDup: pd}, true
	}
	if gid == 0 {
		head := "加到哪个分组？"
		if a.Group != "" {
			head = fmt.Sprintf("没找到「%s」这个分组。加到哪个分组？", a.Group)
		}
		return directResult{Reply: head + "现有：" + groupChoices(d) + "。直接回分组名就行。", PendingAdd: &PendingAdd{URL: a.URL, Title: a.Title}}, true
	}
	return addCard(t, a.URL, a.Title, gid), true
}

func addCard(t *ToolCtx, u, title string, gid int) directResult {
	c := map[string]any{"op": "add", "url": u, "group_id": float64(gid), "group_name": t.Data.GroupNames[gid]}
	if title != "" {
		c["title"] = title
	}
	r, ok := proposeOne(t, "添加到「"+t.Data.GroupNames[gid]+"」", []any{c})
	if ok {
		r += "\n\n标题和描述在确认后由后台自动补抓（不用等）。"
	}
	return directResult{Reply: r}
}

var (
	reDupMove   = regexp.MustCompile(`^(?:好的?|那就|就)?[，, ]*(?:1|①|一|第一个|移|移吧|移过去|移过去吧|移动|移动过去|挪过去|挪吧|放过去)[。！!～~ ]*$`)
	reDupRename = regexp.MustCompile(`^(?:好的?|那就|就)?[，, ]*(?:2|②|二|第二个|改名|改名吧|重命名|改成新名字|用新名字|改吧)[。！!～~ ]*$`)
	rePickGroup = regexp.MustCompile(`^(?:就|那就|那)?(?:加到|放到|放进|加进|存到|放在|加在|到|放)?\s*[「《“"]?(.{1,20}?)[」》”"]?\s*(?:分组|组)?(?:里|里面|吧|去)*[。！!～~ ]*$`)
)

// RunPendingFollowUp 上一轮在等用户选择（网址已收藏 / 没说分组）：这一句是选择就直接出卡
func RunPendingFollowUp(t *ToolCtx, text string, st ConvState) (directResult, bool) {
	tx := strings.TrimSpace(text)
	if t.Guest || !t.Allowed["propose_changes"] {
		return directResult{}, false
	}
	d := t.Data
	if pd := st.PendingDup; pd != nil {
		it, ok := d.ItemByID[pd.ItemID]
		if !ok {
			return directResult{}, false
		}
		switch {
		case reDupMove.MatchString(tx):
			if pd.TargetGroup == 0 {
				return directResult{Reply: "移到哪个分组？现有：" + groupChoices(d) + "。说「把 " + displayTitle(it.Title, it.URL) + " 移到 某分组」就行。"}, true
			}
			r, _ := proposeOne(t, "移动到「"+d.GroupNames[pd.TargetGroup]+"」", []any{map[string]any{"op": "move", "item_id": float64(it.ID), "group_id": float64(pd.TargetGroup), "group_name": d.GroupNames[pd.TargetGroup]}})
			return directResult{Reply: r}, true
		case reDupRename.MatchString(tx):
			if strings.TrimSpace(pd.NewTitle) == "" {
				return directResult{Reply: "改成什么名字？说「把 " + displayTitle(it.Title, it.URL) + " 改名为 新名字」就行。"}, true
			}
			r, _ := proposeOne(t, "修改站名", []any{map[string]any{"op": "edit", "item_id": float64(it.ID), "title": pd.NewTitle}})
			return directResult{Reply: r}, true
		}
	}
	if pa := st.PendingAdd; pa != nil && runeLen(tx) <= 24 && !strings.Contains(tx, "http") {
		m := rePickGroup.FindStringSubmatch(tx)
		if m == nil {
			return directResult{}, false
		}
		gid, _ := groupByName(d, strings.TrimSpace(m[1]))
		if gid == 0 {
			return directResult{}, false
		}
		return addCard(t, pa.URL, pa.Title, gid), true
	}
	return directResult{}, false
}

// ---------------- 描述 ----------------

var (
	reDescAdd   = regexp.MustCompile(`^(?:请)?(?:帮我)?(?:给|把|为)?\s*(.+?)\s*(?:补|加|写|添|补个|加个|写个|补一下|补上|写一下)(?:一下|一个|个|上)?(?:描述|简介|介绍)\s*(?:[:：]|为|成|是)?\s*(.*)$`)
	reDescSet   = regexp.MustCompile(`^(?:请)?(?:帮我)?(?:把)?\s*(.+?)\s*的\s*(?:描述|简介)\s*(?:改成|改为|换成|设为|设成|写成|写为|改)\s*[:：]?\s*(.+)$`)
	reBatchFill = regexp.MustCompile(`^(?:请)?(?:帮我)?(?:批量|一键|统一)?(?:补|补全|补上|补齐|补一下|补一补)(?:一下)?(?:所有|全部|缺的|缺少的|没有的|空的)?(?:的)?(?:描述|简介)(?:吧|都补上)?[。！!～~ ]*$`)
)

// RunDirectDescribe 「给 X 补描述：TEXT」「把 X 的描述改成 TEXT」「补描述」
func RunDirectDescribe(t *ToolCtx, text string) (string, bool) {
	tx := strings.TrimSpace(text)
	d := t.Data
	if reBatchFill.MatchString(tx) {
		if t.Guest || !t.Allowed["propose_changes"] {
			return "你是访客，不能修改面板。", true
		}
		h := d.ComputeHealth()
		if len(h.NoDescription) == 0 {
			return fmt.Sprintf("查过了 %d 个网站导航站，都已经有描述。", h.NavTotal), true
		}
		r, ok := proposeOne(t, fmt.Sprintf("批量补全 %d 个缺描述的站", len(h.NoDescription)), []any{map[string]any{"op": "batch_fill"}})
		if ok {
			r += "\n\n补描述要逐个读网页，可能要一会儿；执行中可以点「停止」，已补的保留。"
		}
		return r, true
	}
	var name, desc string
	if m := reDescSet.FindStringSubmatch(tx); m != nil {
		name, desc = m[1], m[2]
	} else if m := reDescAdd.FindStringSubmatch(tx); m != nil {
		name, desc = m[1], m[2]
	} else {
		return "", false
	}
	name = cleanName(strings.TrimSpace(name))
	desc = strings.TrimSpace(strings.Trim(desc, "「」“”\"'"))
	it, ok := resolveSure(d, name)
	if !ok {
		return "", false
	}
	if t.Guest || !t.Allowed["propose_changes"] {
		return "你是访客，不能修改面板。", true
	}
	if desc == "" {
		return fmt.Sprintf("要给《%s》写什么描述？说「给 %s 补描述：一句话介绍」就行；也可以说「补描述」让我批量自动补所有缺描述的站。", displayTitle(it.Title, it.URL), displayTitle(it.Title, it.URL)), true
	}
	r, _ := proposeOne(t, "修改描述", []any{map[string]any{"op": "edit", "item_id": float64(it.ID), "description": runeSlice(desc, 200)}})
	return r, true
}

// AmbiguousRefReply 「刚才那个删掉」但上一轮列了好几个：列出候选让用户选（不交给模型猜）
func AmbiguousRefReply(listed []MetaSite) string {
	n := len(listed)
	if n > 10 {
		n = 10
	}
	lines := make([]string, n)
	for i := 0; i < n; i++ {
		lines[i] = fmt.Sprintf("%d. 《%s》", i+1, listed[i].Title)
	}
	return "你说的是哪一个？刚才提到的有：\n\n" + strings.Join(lines, "\n") + "\n\n回「删除第2个」或直接说站名就行。面板现在没有任何改动。"
}

// ---------------- 确认后后台补标题/描述 ----------------

// AsyncBackfill 后台任务的启动方式（测试里换成同步或关掉）
var AsyncBackfill = func(f func()) { go f() }

// BackfillTimeout 每个站抓网页的时限
var BackfillTimeout = 8 * time.Second

type backfillJob struct {
	ID          int
	URL         string
	Placeholder string // 标题是占位（域名）时才换成网页标题
	NoDesc      bool
	// IconJSON 新建时写的文字占位图标；后台抓到真图标才替换（只改 icon_json，且只在仍是这个占位时改）。
	// 2026-12-20：原来由前端 fillFavicon 调 itemIcon/edit 整条覆盖（会清空内网地址/备注/打开方式等），改到服务端。
	IconJSON string
}

// backfillJobs 新加的站：标题是域名占位、或没有描述的，确认后后台补抓（不阻塞确认，QA：批量添加 152 秒）
func backfillJobs(executed []ExecItem, changes []PublicChange) []backfillJob {
	byIdx := map[int]Change{}
	for _, pc := range changes {
		byIdx[pc.Index] = pc.Change
	}
	var jobs []backfillJob
	for _, x := range executed {
		if !x.OK || x.Op != "add" || x.ItemID == 0 {
			continue
		}
		c := byIdx[x.Index]
		u := deref(c.URL)
		host := strings.TrimPrefix(searchHost(u), "www.")
		j := backfillJob{ID: x.ItemID, URL: u, NoDesc: strings.TrimSpace(deref(c.Description)) == "", IconJSON: iconJSONFor(deref(c.Title), u)}
		if title := deref(c.Title); title == "" || strings.EqualFold(title, host) {
			j.Placeholder = title
		}
		jobs = append(jobs, j) // 图标总要补抓一次

	}
	if len(jobs) > 20 {
		jobs = jobs[:20]
	}
	return jobs
}

var reTitleSep = regexp.MustCompile(`\s+[-|–—_·]\s+`)

func cleanPageTitle(s string) string {
	s = strings.TrimSpace(s)
	if parts := reTitleSep.Split(s, 2); len(parts) == 2 && runeLen(parts[0]) >= 2 {
		s = parts[0]
	}
	return runeSlice(strings.TrimSpace(s), 40)
}

// RunBackfill 逐个抓网页标题/描述并写库；只在字段仍是占位/空时才写（用户在这期间改过就不动）
func RunBackfill(db *gorm.DB, userID int, jobs []backfillJob) {
	for _, j := range jobs {
		if SiteIconFetcher != nil && j.IconJSON != "" {
			if src, err := SiteIconFetcher(userID, j.URL); err == nil && isLocalIconSrc(src) && (LocalIconExists == nil || LocalIconExists(src)) {
				db.Model(&models.ItemIcon{}).Where("id = ? AND user_id = ? AND icon_json = ?", j.ID, userID, j.IconJSON).Update("icon_json", iconJSONWithSrc(j.IconJSON, src))
			}
		}
		if j.Placeholder == "" && !j.NoDesc {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), BackfillTimeout)
		r, err := SafeFetch(ctx, j.URL, SafeFetchOptions{Timeout: BackfillTimeout, MaxBytes: 128 * 1024})
		cancel()
		if err != nil || r == nil || r.Status >= 400 {
			continue
		}
		meta := PageMeta(r.Text)
		if j.Placeholder != "" && strings.TrimSpace(meta.Title) != "" {
			db.Model(&models.ItemIcon{}).Where("id = ? AND user_id = ? AND title = ?", j.ID, userID, j.Placeholder).Update("title", cleanPageTitle(meta.Title))
		}
		if j.NoDesc && strings.TrimSpace(meta.Description) != "" {
			db.Model(&models.ItemIcon{}).Where("id = ? AND user_id = ? AND (description = '' OR description IS NULL)", j.ID, userID).Update("description", runeSlice(strings.TrimSpace(meta.Description), 120))
		}
	}
}
