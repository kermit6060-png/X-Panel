package aichat

import "strings"

// 停止/纠正短句：客人词不达意或改主意时服务端直接收尾，不让模型续编任务
func IsStopOrCorrection(text string) bool {
	t := strings.TrimSpace(text)
	if len([]rune(t)) > 20 { return false }
	for _, k := range []string{"不要测了","不要你测","别测","别测了","不用测","停","算了","是我记错","记错了","人不明白","不是这个","不对","取消吧","先这样"} {
		if strings.Contains(t, k) { return true }
	}
	return false
}

func IsHealthIntent(text string) bool {
	t := strings.TrimSpace(text)
	for _, k := range []string{"健康报告","体检","收藏体检","面板健康","健康检查"} {
		if strings.Contains(t, k) { return true }
	}
	return false
}
