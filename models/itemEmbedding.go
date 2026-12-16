package models

// ItemEmbedding 站点语义向量（AI 对话模糊找站），hash 变了才重算
type ItemEmbedding struct {
	BaseModel
	UserId uint   `gorm:"index:idx_user_item,unique" json:"userId"`
	ItemId int    `gorm:"index:idx_user_item,unique" json:"itemId"`
	Hash   string `gorm:"type:varchar(32)" json:"hash"`
	Vector string `gorm:"type:text" json:"-"`
}
