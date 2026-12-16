package models

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"
)

// 个人 API Key：供外部智能体/脚本调用面板接口。
// 明文只在创建时返回一次，库里只存 SHA-256 哈希与前缀（用于列表辨认）。
const (
	ApiKeyScopeRead  = "read"
	ApiKeyScopeWrite = "write"

	ApiKeyPrefix = "xpk_"
)

type ApiKey struct {
	BaseModel
	UserId     uint       `gorm:"index" json:"userId"`
	Name       string     `gorm:"type:varchar(64)" json:"name"`
	KeyHash    string     `gorm:"uniqueIndex;type:varchar(64)" json:"-"`
	KeyPrefix  string     `gorm:"type:varchar(16)" json:"keyPrefix"`
	Scope      string     `gorm:"type:varchar(16)" json:"scope"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
}

// GenerateApiKey 生成明文钥匙，形如 xpk_<43 位 base64url>。
func GenerateApiKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return ApiKeyPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

func HashApiKey(plain string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(plain)))
	return hex.EncodeToString(sum[:])
}

// ApiKeyDisplayPrefix 取明文前 12 位作列表辨认用，不足以反推钥匙。
func ApiKeyDisplayPrefix(plain string) string {
	plain = strings.TrimSpace(plain)
	if len(plain) > 12 {
		return plain[:12]
	}
	return plain
}

func IsApiKeyFormat(plain string) bool {
	plain = strings.TrimSpace(plain)
	return strings.HasPrefix(plain, ApiKeyPrefix) && len(plain) >= len(ApiKeyPrefix)+32
}

func (m *ApiKey) MatchesPlain(plain string) bool {
	return subtle.ConstantTimeCompare([]byte(m.KeyHash), []byte(HashApiKey(plain))) == 1
}
