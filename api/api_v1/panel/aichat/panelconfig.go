package aichat

// 面板级 AI 配置（QA r3 #2）。
//
// 现象：管理员对话正常，普通用户 qa-user 在同一个面板里直接收到模型服务的 401 "Invalid API key"。
// 根因：AI 设置（module_config 里的 aiConfig）是按 user_id 存的，原来的接线 aiV3Config(userID) 用“当前登录用户”的
// 那一行去读——普通用户没有配置（或残留一份旧/空的），于是拿着错的密钥去调模型。
// 现在：所有人（管理员、普通用户、公开模式访客、后台管家）一律用管理员在面板 AI 设置里配的那一套。
// 配置只在服务端用来调模型，任何接口都不返回它；普通用户也不能借此改它。

import (
	"sun-panel/models"

	"gorm.io/gorm"
)

// RoleAdmin 与 sun-panel 用户表一致：1 = 管理员，2 = 普通用户
const RoleAdmin = 1

// PanelConfigOwner AI 设置归属的用户 id：最早创建的、未删除的管理员；没有管理员时取最早的用户；都没有返回 0。
func PanelConfigOwner(db *gorm.DB) int {
	if db == nil {
		return 0
	}
	var ids []uint
	db.Model(&models.User{}).Where("role = ?", RoleAdmin).Order("id ASC").Limit(1).Pluck("id", &ids)
	if len(ids) == 0 || ids[0] == 0 {
		ids = nil
		db.Model(&models.User{}).Order("id ASC").Limit(1).Pluck("id", &ids)
	}
	if len(ids) == 0 {
		return 0
	}
	return int(ids[0])
}

// PanelConfig 面板级 AI 配置：不管是谁在问，都用面板主人（管理员）的 AI 设置。
// fallbackUserID 只在库里一个用户都找不到时使用（理论上不会发生）。
func (d Deps) PanelConfig(fallbackUserID int) (chat AIConfig, base AIConfig) {
	if d.Config == nil {
		return AIConfig{}, AIConfig{}
	}
	owner := 0
	if d.DB != nil {
		owner = PanelConfigOwner(d.DB())
	}
	if owner <= 0 {
		owner = fallbackUserID
	}
	return d.Config(owner)
}
