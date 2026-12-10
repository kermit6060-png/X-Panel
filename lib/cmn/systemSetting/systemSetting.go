package systemSetting

import (
	"encoding/json"
	"errors"
	"strings"
	"sun-panel/lib/cache"
	"sun-panel/models"

	"gorm.io/gorm"
)

const (
	SYSTEM_APPLICATION         = "system_application"
	SYSTEM_EMAIL               = "system_email"
	DISCLAIMER                 = "disclaimer"                 // 免责声明 储存类型：字符串
	WEB_ABOUT_DESCRIPTION      = "web_about_description"      // 关于的描述信息
	PANEL_PUBLIC_USER_ID       = "panel_public_user_id"       // 公开访问模式用户id *uint|null
	PANEL_MULTI_ACCOUNT_SWITCH = "panel_multi_account_switch" // 多账号切换开关 bool（默认 false）
	PANEL_SLOGAN_CONFIG        = "panel_slogan_config"        // 全站 Slogan 配置（面板 + 插件，仅管理员可改）
)

const (
	PanelSloganMaxRunes     = 80
	ExtensionSloganMaxRunes = 40
)

type SloganConfig struct {
	PanelSlogan     string `json:"panelSlogan"`
	ExtensionSlogan string `json:"extensionSlogan"`
}

type SystemSettingCache struct {
	Cache cache.Cacher[interface{}]
}

type Email struct {
	Host     string `json:"host" binding:"required"`
	Port     int    `json:"port" binding:"required"`
	Mail     string `json:"mail" binding:"required,email"`
	Password string `json:"password" binding:"required"`
}

type Register struct {
	EmailSuffix  string `json:"emailSuffix"`  // 注册邮箱后缀
	OpenRegister bool   `json:"openRegister"` // 开放注册
}

type Login struct {
	LoginCaptcha bool `json:"loginCaptcha"` // 登录验证码
}

type ApplicationSetting struct {
	Register
	Login
	WebSiteUrl string `json:"webSiteUrl"` // 站点地址
}

var (
	ErrorNoExists = errors.New("no exists")
)

// 系统配置启用缓存功能
func (s *SystemSettingCache) GetValueString(configName string) (result string, err error) {
	if s.Cache != nil {
		if v, ok := s.Cache.Get(configName); ok {
			if v1, ok1 := v.(string); ok1 {
				return v1, nil
			}
		}
	}

	mSetting := models.SystemSetting{}
	result, err = mSetting.Get(configName)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			err = ErrorNoExists
		}
		// 数据库错误或不存在时绝不将空值写入 5 小时全局缓存，防止缓存毒化
		return "", err
	}
	if s.Cache != nil {
		s.Cache.SetDefault(configName, result)
	}
	return result, nil
}

// value 需为指针
func (s *SystemSettingCache) GetValueByInterface(configName string, value interface{}) error {
	if s.Cache != nil {
		if v, ok := s.Cache.Get(configName); ok {
			if str, sok := v.(string); sok {
				if err := json.Unmarshal([]byte(str), value); err != nil {
					return err
				}
				return nil
			}
		}
	}

	mSetting := models.SystemSetting{}
	result, err := mSetting.Get(configName)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrorNoExists
		}
		return err
	}
	if err := json.Unmarshal([]byte(result), value); err != nil {
		return err
	}
	if s.Cache != nil {
		s.Cache.SetDefault(configName, result)
	}
	return nil
}

func (s *SystemSettingCache) Set(configName string, configValue interface{}) error {
	mSetting := models.SystemSetting{}
	if err := mSetting.Set(configName, configValue); err != nil {
		return err
	}
	// 先写库成功再删缓存，避免并发读在写库前将旧值回填进缓存
	if s.Cache != nil {
		s.Cache.Delete(configName)
	}
	return nil
}

// GetMultiAccountSwitchEnabled 读取全站「多账号切换」持久化开关（默认关闭）。
func GetMultiAccountSwitchEnabled(s *SystemSettingCache) bool {
	if s == nil {
		return false
	}
	var enabled bool
	if err := s.GetValueByInterface(PANEL_MULTI_ACCOUNT_SWITCH, &enabled); err != nil {
		return false
	}
	return enabled
}

// IsMultiAccountSwitchEffective 判断全站「多账号切换」是否生效：开关已开启且全站存在至少 2 个账号。
func IsMultiAccountSwitchEffective(s *SystemSettingCache, db *gorm.DB) bool {
	if !GetMultiAccountSwitchEnabled(s) || db == nil {
		return false
	}
	var userCount int64
	if err := db.Model(&models.User{}).Count(&userCount).Error; err != nil || userCount < 2 {
		return false
	}
	return true
}

// IsPublicVisitEnabled 判断是否已配置启用状态的公开访问账号（仅返回布尔值，不暴露账号信息）。
func IsPublicVisitEnabled(s *SystemSettingCache, db *gorm.DB) bool {
	if s == nil || db == nil {
		return false
	}
	var userId *uint
	if err := s.GetValueByInterface(PANEL_PUBLIC_USER_ID, &userId); err != nil || userId == nil || *userId == 0 {
		return false
	}
	var count int64
	if err := db.Model(&models.User{}).Where("id = ? AND status = ?", *userId, 1).Count(&count).Error; err != nil || count == 0 {
		return false
	}
	return true
}

// SanitizeSloganText 清洗单条 Slogan 文本：将换行与制表符折叠为空格、去除控制字符与首尾空白，并按 Unicode 字符数截断。
func SanitizeSloganText(raw string, maxRunes int) string {
	if raw == "" || maxRunes <= 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if r == '\r' || r == '\n' || r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" {
		return ""
	}
	runes := []rune(cleaned)
	if len(runes) > maxRunes {
		cleaned = strings.TrimSpace(string(runes[:maxRunes]))
	}
	return cleaned
}

func SanitizeSloganConfig(cfg SloganConfig) SloganConfig {
	return SloganConfig{
		PanelSlogan:     SanitizeSloganText(cfg.PanelSlogan, PanelSloganMaxRunes),
		ExtensionSlogan: SanitizeSloganText(cfg.ExtensionSlogan, ExtensionSloganMaxRunes),
	}
}

// GetSloganConfig 读取全站 Slogan 配置；空字符串代表使用多语言默认文案。
func GetSloganConfig(s *SystemSettingCache) SloganConfig {
	if s == nil {
		return SloganConfig{}
	}
	var cfg SloganConfig
	if err := s.GetValueByInterface(PANEL_SLOGAN_CONFIG, &cfg); err != nil {
		return SloganConfig{}
	}
	return SanitizeSloganConfig(cfg)
}

// SetSloganConfig 清洗并持久化全站 Slogan 配置。
func SetSloganConfig(s *SystemSettingCache, cfg SloganConfig) (SloganConfig, error) {
	cleaned := SanitizeSloganConfig(cfg)
	if s == nil {
		return cleaned, errors.New("system setting cache is nil")
	}
	if err := s.Set(PANEL_SLOGAN_CONFIG, cleaned); err != nil {
		return cleaned, err
	}
	return cleaned, nil
}
