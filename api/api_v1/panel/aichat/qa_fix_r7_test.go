package aichat

import "testing"

func TestStopCorrection(t *testing.T) {
	for _, s := range []string{"不要你测了", "是我记错组了", "是我记错了，人不明白吗", "算了"} {
		if !IsStopOrCorrection(s) {
			t.Errorf("want stop: %s", s)
		}
	}
	for _, s := range []string{"把HARK Ai加到人工智能组", "健康报告"} {
		if IsStopOrCorrection(s) {
			t.Errorf("not stop: %s", s)
		}
	}
}
func TestHealthIntent(t *testing.T) {
	for _, s := range []string{"健康报告", "给我体检一下"} {
		if !IsHealthIntent(s) {
			t.Errorf("want health: %s", s)
		}
	}
}
func TestOrganizeIncomplete(t *testing.T) {
	if !IsOrganizeIntent("人工智能组，不完整 的修好") {
		t.Error("want organize")
	}
}
