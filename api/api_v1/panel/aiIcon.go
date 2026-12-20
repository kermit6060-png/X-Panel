package panel

// AI 确认卡「补图标」的服务端实现（2026-12-20）。
// 复用手动编辑里「站点图标→获取」同一条链路（FetchPageIconsWithClient 取候选 → fetchCandidateImage 下载校验 →
// 落盘到 site-icon 目录 + 文件表），返回本地 src。抓不到就返回 ""，由 aichat 记 ✗「这个站没找到图标」，
// 绝不退回文字图标冒充成功，也不把第三方外链写进库（外链失效就是破图）。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"sun-panel/api/api_v1/panel/aichat"
	"sun-panel/global"
	"sun-panel/lib/siteFavicon"
	"sun-panel/models"
)

var aiSiteIcon = &SiteIcon{}

func init() {
	aichat.SiteIconFetcher = fetchSiteIconLocal
	aichat.LocalIconExists = localIconExists
}

func fetchSiteIconLocal(userID int, siteURL string) (string, error) {
	targetURL := normalizeSiteInputURL(siteURL)
	parsedURL, err := siteFavicon.ValidateTargetURL(targetURL)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), siteIconTotalTimeout+3*time.Second)
	defer cancel()
	_, candidates := siteFavicon.FetchPageIconsWithClient(ctx, aiSiteIcon.httpClient(), targetURL)
	var data []byte
	var ext string
	for _, cand := range candidates {
		if b, e, ferr := aiSiteIcon.fetchCandidateImage(ctx, cand.URL); ferr == nil && len(b) > 0 {
			// 2026-12-21 实测：example.com 没有图标时 favicon.im 回一张灰圆 +「f」的占位 SVG，被当成补好了。
			// 第三方兜底服务生成的字母占位图不算这个站的图标，跳过，抓不到就 ✗
			if isPlaceholderIcon(b, e) {
				continue
			}
			data, ext = b, e
			break
		}
	}
	if len(data) == 0 {
		return "", errors.New("no icon")
	}
	hostSlug := sanitizeSiteHostSlug(parsedURL.Hostname())
	body := sha256.Sum256(data)
	idSum := sha256.Sum256([]byte(hostSlug + "|" + hex.EncodeToString(body[:])))
	relPath := siteIconLocalRelPath(uint(userID), hostSlug, hex.EncodeToString(idSum[:])[:16], ext)
	if st, statErr := os.Stat(relPath); statErr != nil || st.Size() == 0 {
		if err := os.MkdirAll(filepath.Dir(relPath), 0755); err != nil {
			return "", err
		}
		tmp := relPath + ".tmp"
		if err := os.WriteFile(tmp, data, 0644); err != nil {
			return "", err
		}
		if err := os.Rename(tmp, relPath); err != nil {
			_ = os.Remove(tmp)
			return "", err
		}
	}
	if global.Db != nil {
		var existing models.File
		if global.Db.Where("user_id = ? AND src = ?", userID, relPath).Limit(1).Find(&existing); existing.ID == 0 {
			name := strings.TrimSpace(parsedURL.Hostname())
			if name == "" {
				name = "site-icon"
			}
			_ = global.Db.Create(&models.File{UserId: uint(userID), FileName: truncateRunes(name, 80), Ext: ext, Src: relPath, FileType: "icon"}).Error
		}
	}
	return igoutuPublicURL(relPath), nil
}

var (
	reSVGText  = regexp.MustCompile(`(?is)<text[^>]*>\s*([^<]{0,3})\s*</text>`)
	reSVGShape = regexp.MustCompile(`(?i)<(path|polygon|polyline|image|g\b|use|rect|ellipse|line)`)
)

// isPlaceholderIcon 第三方图标服务给不存在图标的站生成的「字母占位图」：SVG 里只有圆/背景 + 1~3 个字符的文字，
// 没有任何路径或图片。真正的 SVG 图标（如 GitHub）都是 path。
func isPlaceholderIcon(data []byte, ext string) bool {
	if !strings.EqualFold(ext, ".svg") {
		return false
	}
	s := string(data)
	if len(s) > 4096 || !reSVGText.MatchString(s) {
		return false
	}
	return !reSVGShape.MatchString(s)
}

// localIconExists 本地图标 src（/uploads/... 或配置的 source_path 下）对应的文件确实存在且非空
func localIconExists(src string) bool {
	s := strings.TrimSpace(src)
	if s == "" || strings.Contains(s, "://") || strings.HasPrefix(s, "//") {
		return false
	}
	for _, p := range []string{"." + s, s} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 0 {
			return true
		}
	}
	return false
}
