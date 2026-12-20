package aichat

// 死链报告后的追问（2026-12-20，用户本地版实测）。
//
// 现象：「检测死链」→ 报告（死链 2：纽约时报 连接超时·经代理；IPW.cn NXDOMAIN；拦截探测 17；证书警告 1）。
// 用户「很多是好的啊」→ AI「你说得对，上一轮偏严了，重新筛一遍」，列表几乎原样重复，还编了一句
// 「其他站：均能正常访问（本次未逐个测，但浏览器打开没问题）」，末尾被拼上「（注意：这次没有生成确认卡…）」，
// 底部站点卡是无关的 TradingView/Muse。用户「还有很多是好的，有外网就可以打开啊」→ 几乎逐字复读。
//
// 根因：
//  1. 追问交给模型，模型又调 check_links；服务端「模型回答缺名单 → 补完整名单」(MissingNames) 把整份报告再贴一遍 → 复读。
//  2. 检测数据没变，模型只能口头认错（「偏严了」），结论原样；也没有工具/卡片能把“用户确认能打开”落到数据上。
//  3. 模型自由发挥「均能正常访问」「浏览器打开没问题」——它没有浏览器、也没检测那些站，没有任何拦截。
//  4. 幻觉确认卡护栏（ClaimsCard / AsksTextConfirm）不看本轮有没有写意图：回答里有“卡片如下”一类字样就拼上
//     「这次没有生成确认卡…请再说一次要怎么改」——用户根本没要改。
//  5. PickSites 从本轮见过的全部站（含检索候选）里按标题子串匹配挑卡片，英文短标题会误中。
//
// 修复（通用，不针对这两个站）：
//   - 上一轮是死链报告、这一轮在质疑结论（是好的 / 能打开 / 外网 / 代理 / 误报 …）→ 服务端直出，不交模型：
//     只用库里的检测记录回答；明确说探测是从服务器网络（含代理）发出的，和用户浏览器不同；不重新下结论、不口头认错；
//     给「忽略检测」确认卡（用户点名了站就只给那几个），点确认才改，不说“已改”。
//   - 模型回答里“没检测却说正常/没问题”的句子删掉（StripUntestedClaims）。
//   - 补完整名单只在本轮就是检测请求时做，追问轮不再贴整份报告。
//   - 护栏提示只在本轮确有写意图时拼；站点卡标题按词边界匹配。

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// TopicLinkCheck 本轮是死链报告（存在 TurnMeta.Topic，下一轮据此识别追问）
const TopicLinkCheck = "linkcheck"

var (
	reLinkDispute = regexp.MustCompile(`(?i)(是好的|好的啊|没坏|没挂|没死|能打开|能开|打得开|打的开|可以打开|可以访问|能访问|访问正常|正常(打开|访问)|不是死链|误报|误判|不准|不对吧|外网|翻墙|梯子|科学上网|代理|vpn|vps|网络问题|我这(边|里)?(能|可以))`)
	// 带明确删改动词的交给原有写操作流程（删死链走确认卡）
	reLinkDisputeNeg = regexp.MustCompile(`(删除|删掉|删了|移除|清理|移到|挪到|改成|修改)`)
)

// IsLinkDispute 上一轮是死链报告时，这句话是不是在质疑/补充检测结论（只读，不含删改）
func IsLinkDispute(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" || runeLen(t) > 80 || reLinkDisputeNeg.MatchString(t) {
		return false
	}
	return reLinkDispute.MatchString(t)
}

var reViaProxy = regexp.MustCompile(`(代理|proxy|fake-?ip|198\.18\.)`)

// LinkFollowUp 用库里的检测记录回答追问，并给「忽略检测」确认卡。返回回答文本（卡片在 tc.Proposal）。
// 调用前 tc.Probed 应为 true：追问不重新探测（同一台服务器、同一条代理，再测结果也一样，反而拖慢）。
func LinkFollowUp(tc *ToolCtx, userText string) string {
	res := RunTool(tc, "check_links", "{}")
	if ok, _ := res["ok"].(bool); !ok || tc.LinkReport == nil {
		return "检测记录这次没读出来，没法核对。面板没有改动，稍后再说「检测死链」重新看。"
	}
	r := tc.LinkReport
	var b strings.Builder
	viaProxy := false
	for _, l := range [][]LinkEntry{r.Dead, r.Suspect, r.CertWarn} {
		for _, e := range l {
			if reViaProxy.MatchString(e.Reason) {
				viaProxy = true
			}
		}
	}
	b.WriteString("这次没有重新检测，下面说的都是库里已有的检测记录，结论我不会只凭一句话改。\n\n")
	b.WriteString("你说的情况很可能是真的：死链检测是从部署面板的服务器发请求")
	if viaProxy {
		b.WriteString("（部分记录显示经过了服务器上的代理）")
	}
	b.WriteString("，走的是服务器的网络，和你浏览器的网络不一样。服务器那边连不上，不等于你那边打不开——你有外网/代理能打开的站，多半是网络问题，不是站挂了。\n\n")

	line := func(e LinkEntry) string {
		return fmt.Sprintf("- %s — %s", e.Title, e.Reason)
	}
	if r.DeadCount+r.SuspectCount == 0 {
		b.WriteString("按检测记录，目前没有算作死链或疑似的站。")
	} else {
		if r.DeadCount > 0 {
			fmt.Fprintf(&b, "检测记录里算作死链的 %d 个：\n", r.DeadCount)
			for i, e := range r.Dead {
				if i >= LinkListCap {
					fmt.Fprintf(&b, "- 另 %d 个\n", r.DeadCount-i)
					break
				}
				b.WriteString(line(e) + "\n")
			}
		}
		if r.SuspectCount > 0 {
			fmt.Fprintf(&b, "疑似 %d 个（只失败过一轮或临时错误）：\n", r.SuspectCount)
			for i, e := range r.Suspect {
				if i >= LinkListCap {
					fmt.Fprintf(&b, "- 另 %d 个\n", r.SuspectCount-i)
					break
				}
				b.WriteString(line(e) + "\n")
			}
		}
	}
	if r.BlockedCount+r.CertCount > 0 {
		fmt.Fprintf(&b, "\n另外「可能拦截探测」%d 个、「证书警告」%d 个本来就不算死链，不建议删。", r.BlockedCount, r.CertCount)
	}
	if r.OKCount > 0 {
		fmt.Fprintf(&b, "%d 个站的检测记录是正常的。", r.OKCount)
	}
	if r.NotChecked > 0 {
		fmt.Fprintf(&b, "还有 %d 个站没检测过，我对它们不下结论。", r.NotChecked)
	}

	// 卡片：用户点名了站就只给那几个；否则给全部死链 + 疑似（可逐条取消）
	targets := pickNamedEntries(userText, append(append([]LinkEntry{}, r.Dead...), r.Suspect...))
	if len(targets) == 0 {
		targets = append(append([]LinkEntry{}, r.Dead...), r.Suspect...)
	}
	if len(targets) > 20 {
		targets = targets[:20]
	}
	if len(targets) > 0 && !tc.Guest && tc.Allowed["propose_changes"] {
		changes := make([]map[string]any, 0, len(targets))
		for _, e := range targets {
			changes = append(changes, map[string]any{"op": "ignore_link", "item_id": e.ID, "item_name": e.Title})
		}
		args, _ := json.Marshal(map[string]any{"summary": "你确认能打开的站标记为忽略检测", "changes": changes})
		RunTool(tc, "propose_changes", string(args))
	}
	if tc.Proposal != nil {
		b.WriteString("\n\n你确认能打开的站，可以标记为「忽略检测」，以后不再算死链、也不再检测。确认卡在下面，默认全选，能打开的留着勾、打不开的取消勾，点确认才会改；不点就什么都不变。")
	} else if r.DeadCount+r.SuspectCount > 0 {
		b.WriteString("\n\n面板没有改动。")
	}
	return strings.TrimSpace(b.String())
}

// pickNamedEntries 用户话里点名的站（按标题或域名）
func pickNamedEntries(text string, list []LinkEntry) []LinkEntry {
	low := strings.ToLower(text)
	var out []LinkEntry
	for _, e := range list {
		t := strings.ToLower(strings.TrimSpace(e.Title))
		h := strings.TrimPrefix(searchHost(e.URL), "www.")
		if (runeLen(t) >= 2 && strings.Contains(low, t)) || (h != "" && strings.Contains(low, strings.ToLower(h))) {
			out = append(out, e)
		}
	}
	return out
}

// ---------------- 未检测的结论 ----------------

var (
	reUntestedAdmit = regexp.MustCompile(`(未|没有?|并未|还没)(逐个|逐一|实际|真正|单独|一一)?(测|检测|测试|验证|核实|访问)`)
	reOKClaim       = regexp.MustCompile(`(均|都|全部|全都)?(能|可以|可)?正常(访问|打开)|没问题|都正常|均正常|能打开|可以打开`)
	reBrowserClaim  = regexp.MustCompile(`(我|已)?(用|在)?浏览器(里)?(打开|访问|试)(了|过)?[^。！？\n]{0,6}(没问题|正常|能打开|可以打开)`)
)

// UntestedClaim 一句话是不是“没检测却下了正常结论”（或声称自己用浏览器打开过）
func UntestedClaim(sn string) bool {
	if reUntestedAdmit.MatchString(sn) && reOKClaim.MatchString(sn) {
		return true
	}
	// 「浏览器打开没问题」：AI 没有浏览器；报告图例里的“你在浏览器里一般能正常打开”是说用户，不算
	return reBrowserClaim.MatchString(sn) && !strings.Contains(sn, "你")
}

// StripUntestedClaims 删掉没有检测依据的“正常/没问题”结论。返回清洗后的文本和删掉的句数。
func StripUntestedClaims(reply string) (string, int) {
	n := 0
	var b strings.Builder
	for _, line := range strings.Split(reply, "\n") {
		kept := ""
		for _, sn := range reSentence.FindAllString(line, -1) {
			if UntestedClaim(sn) {
				n++
				continue
			}
			kept += sn
		}
		if strings.TrimSpace(kept) == "" && strings.TrimSpace(line) != "" {
			continue
		}
		b.WriteString(kept)
		b.WriteString("\n")
	}
	if n == 0 {
		return reply, 0
	}
	return strings.TrimSpace(b.String()), n
}

// ---------------- 「已删除 / 已补好」类完成说法 ----------------

var (
	reDoneClaim = regexp.MustCompile(`(已|已经|帮你|给你|替你)(经)?(把[^。！？\n]{0,24})?(删除|删掉|删了|添加|加上|加好|加进|移动|移到|挪到|修改|改好|改成|改为|补好|补上|补全|补齐|更新|新建|创建|标记|恢复|撤销)`)
	reDoneNeg   = regexp.MustCompile(`(没有|没|未|不会|不能|无法|失败|如果|若|要不要|是否|可以|吗|？|\?)`)
)

// DoneClaim 一句话是不是在说“已经改好了”（模型从不执行写操作，写操作只能经确认卡）
func DoneClaim(sn string) bool { return reDoneClaim.MatchString(sn) && !reDoneNeg.MatchString(sn) }

// StripDoneClaims 删掉“已删除/已添加/已补好”这类完成说法。返回清洗后的文本和删掉的句数。
func StripDoneClaims(reply string) (string, int) {
	n := 0
	var b strings.Builder
	for _, line := range strings.Split(reply, "\n") {
		kept := ""
		for _, sn := range reSentence.FindAllString(line, -1) {
			if DoneClaim(sn) {
				n++
				continue
			}
			kept += sn
		}
		if strings.TrimSpace(kept) == "" && strings.TrimSpace(line) != "" {
			continue
		}
		b.WriteString(kept)
		b.WriteString("\n")
	}
	if n == 0 {
		return reply, 0
	}
	return strings.TrimSpace(b.String()), n
}

// CapIDListLines 模型回答「#编号 站名」名单护栏（2026-12-19 实测刷屏，合并 Hark 包时恢复）：
// 编的 id、id 与站名对不上、重复行删掉；真名单最多留 20 行，超出的收起并注明。
var reIDListLine = regexp.MustCompile(`^\s*(?:[-*]\s*)?#(\d+)\s+(.+)$`)

func CapIDListLines(reply string, d *PanelData) string {
	if d == nil {
		return reply
	}
	lines := strings.Split(reply, "\n")
	seen := map[int]bool{}
	kept := make([]string, 0, len(lines))
	removed, idLines := 0, 0
	for _, line := range lines {
		m := reIDListLine.FindStringSubmatch(line)
		if m == nil {
			kept = append(kept, line)
			continue
		}
		var id int
		fmt.Sscanf(m[1], "%d", &id)
		it, ok := d.ItemByID[id]
		if !ok || seen[id] || !strings.Contains(m[2], it.Title) {
			removed++
			continue
		}
		seen[id] = true
		idLines++
		if idLines > 20 {
			removed++
			continue
		}
		kept = append(kept, line)
	}
	if removed == 0 {
		return reply
	}
	out := strings.TrimSpace(strings.Join(kept, "\n"))
	note := fmt.Sprintf("（名单里有 %d 行对不上或重复，已收起。）", removed)
	if out == "" {
		return note
	}
	return out + "\n" + note
}
