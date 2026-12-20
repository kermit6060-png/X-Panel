package aichat

// 确认卡状态由服务端说了算（QA r3 #4 / D-3）。
//
// 现象：确认删除卡后刷新，站又回来了，卡也变回“待确认”。
// 链路：claim → executing → 前端调 itemIcon/deletes → 前端回报 /result → done。
// 只要最后一步没到（前端回调失败、刷新/关页发生在执行或 10 秒撤销窗口里、网络断开），库里就一直是 executing，
// 而会话接口只回 proposalStatus=executing，前端把“不认识的状态”当成 pending 重新给“确认”。
// 另外 /result 没有状态保护：迟到的 cancelled 能把 done 改成 cancelled，status 也可以被任意覆盖。
//
// 现在：
//   - ReconcileProposal：卡停在 executing 时，按数据库实际状态核对每一条改动；全部已生效 → 服务端直接记 done
//     （删除的顺便记回收站），不再依赖前端回报。会话接口、claim、/result 都先核对一次。
//   - 卡一旦被确认就再也不会回到 pending（没有任何代码把状态写回 pending，SetProposalStatusGuarded 也拒绝）。
//   - 停在 executing 且超过 20 秒、并且还有没生效的条目：会话接口给 proposalRetry=true，前端显示“未完成，可重新确认”；
//     再次确认会用最新数据重新校验，已生效的条目（例如已经删掉的站）被拒绝，不会重复执行。
//   - /result：cancelled 只能从 pending/executing 变过去；已 done/partial/failed 的卡不会被迟到的取消改掉；
//     前端报“删除成功”但站其实还在（且没撤销）时，以数据库为准记为失败。

import (
	"fmt"
	"strings"

	"sun-panel/models"

	"gorm.io/gorm"
)

// 改动是否已在数据库里生效
const (
	appliedNo      = 0
	appliedYes     = 1
	appliedUnknown = 2
)

// changeApplied 按当前数据判断一条改动是否已生效。d 是 LoadPanel(guest=false) 的结果（不含软删的站）。
func changeApplied(db *gorm.DB, userID int, d *PanelData, c Change) int {
	switch c.Op {
	case "delete":
		if _, alive := d.ItemByID[c.ItemID]; alive {
			return appliedNo
		}
		return appliedYes // 软删了（或整行都没了）
	case "move":
		it, ok := d.ItemByID[c.ItemID]
		if !ok {
			return appliedUnknown // 站已经不在了，谈不上移没移
		}
		if it.GID == c.GroupID {
			return appliedYes
		}
		return appliedNo
	case "edit":
		it, ok := d.ItemByID[c.ItemID]
		if !ok {
			return appliedUnknown
		}
		if c.Title != nil && strings.TrimSpace(*c.Title) != strings.TrimSpace(it.Title) {
			return appliedNo
		}
		if c.Description != nil && strings.TrimSpace(*c.Description) != strings.TrimSpace(it.Description) {
			return appliedNo
		}
		if c.URL != nil && NormalizeURLForDup(*c.URL) != NormalizeURLForDup(it.URL) {
			return appliedNo
		}
		return appliedYes
	case "add":
		k := NormalizeURLForDup(deref(c.URL))
		if k == "" {
			return appliedUnknown
		}
		for _, it := range d.Items {
			if it.URL != "" && NormalizeURLForDup(it.URL) == k && (c.GroupID == 0 || it.GID == c.GroupID) {
				return appliedYes
			}
		}
		return appliedNo
	case "create_group":
		for _, g := range d.Groups {
			if g.Title == deref(c.Title) {
				return appliedYes
			}
		}
		return appliedNo
	case "fill_icon":
		// 补图标：要有图（HasIcon 统一口径）且是落在本地的图片；文字图标、外链都不算补好
		if it, ok := d.ItemByID[c.ItemID]; ok {
			if HasIcon(it) && isLocalIconSrc(iconSrc(it.IconJSON)) && (LocalIconExists == nil || LocalIconExists(iconSrc(it.IconJSON))) {
				return appliedYes
			}
			return appliedNo
		}
		return appliedUnknown
	case "ignore_link":
		if IgnoredLinkIDs(db, userID)[c.ItemID] {
			return appliedYes
		}
		return appliedNo
	case "batch_fill":
		// 批量补描述：网站导航站全部有描述才算生效；还有缺的就是没补完（部分成功不算 ✓，假成功 #6）
		if len(d.ComputeHealth().NoDescription) == 0 {
			return appliedYes
		}
		return appliedNo
	}
	return appliedUnknown // 不认识的操作：核对不了
}

// ReconcileProposal 卡停在 executing 时按数据库核对；全部生效就由服务端记成 done。返回（可能更新过的）卡。
// 只在 executing 时动作；其它状态原样返回。
func ReconcileProposal(db *gorm.DB, p *Proposal, userID int) *Proposal {
	if p == nil || p.Status != "executing" || len(p.Changes) == 0 {
		return p
	}
	d, err := LoadPanel(db, userID, false)
	if err != nil {
		return p
	}
	results := make([]ResultItem, len(p.Changes))
	for i, c := range p.Changes {
		if changeApplied(db, userID, d, c) != appliedYes {
			return p // 还有没生效（或判断不了）的条目：保持 executing，20 秒后允许重新确认
		}
		results[i] = ResultItem{Index: i, OK: true, Error: ""}
	}
	for _, c := range p.Changes {
		if c.Op == "delete" && isSoftDeleted(db, userID, c.ItemID) {
			ti := TrashItem{ID: c.ItemID, Title: deref(c.Title)}
			if c.Snapshot != nil {
				ti.URL = c.Snapshot.URL
			}
			_ = RecordTrash(db, userID, ti, "AI 删除")
		}
	}
	if ok, _ := SetProposalStatusGuarded(db, p.ID, userID, "done", results, "executing"); ok {
		p.Status = "done"
		p.UpdatedAt = nowMs()
	} else if fresh := GetProposal(db, p.ID, userID); fresh != nil {
		return fresh
	}
	return p
}

// SetProposalStatusGuarded 只在当前状态属于 from 时才改（原子），返回是否改成功。绝不允许改回 pending。
func SetProposalStatusGuarded(db *gorm.DB, id string, userID int, status string, results any, from ...string) (bool, error) {
	if status == "pending" {
		return false, fmt.Errorf("确认卡不能回到待确认状态")
	}
	up := map[string]any{"status": status, "updated_at": nowMs()}
	if results != nil {
		up["results"] = toJSON(results)
	}
	q := db.Model(&models.AiProposal{}).Where("id = ? AND user_id = ?", id, userID)
	if len(from) > 0 {
		q = q.Where("status IN ?", from)
	}
	res := q.Updates(up)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// ProposalRetryable 卡停在 executing 超过 ReclaimAfterMs（前端没回报、数据也没全部生效）：可以重新确认
func ProposalRetryable(p *Proposal) bool {
	return p != nil && p.Status == "executing" && nowMs()-p.UpdatedAt > ReclaimAfterMs
}

// removeTrashIfAlive 撤销了删除（站又活过来）时，把回收站记录去掉
func removeTrashIfAlive(db *gorm.DB, userID, itemID int) {
	var n int64
	db.Model(&models.ItemIcon{}).Where("id = ? AND user_id = ?", itemID, userID).Count(&n)
	if n > 0 {
		db.Where("user_id = ? AND item_id = ?", userID, itemID).Delete(&models.SmartTrash{})
	}
}
