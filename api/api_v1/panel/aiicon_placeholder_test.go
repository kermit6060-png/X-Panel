package panel

import "testing"

func TestIsPlaceholderIcon(t *testing.T) {
	ph := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">
  <circle cx="50" cy="50" r="40" fill="#808080" />
  <text x="50" y="65" font-size="50" fill="white" text-anchor="middle">f</text>
</svg>`)
	if !isPlaceholderIcon(ph, ".svg") {
		t.Fatal("favicon.im 字母占位图应识别为占位")
	}
	gh := []byte(`<svg width="32" height="32" viewBox="0 0 32 32"><path d="M16 0C7.16 0 0 7.16 0 16"/></svg>`)
	if isPlaceholderIcon(gh, ".svg") {
		t.Fatal("真 SVG 图标不应被拒")
	}
	if isPlaceholderIcon([]byte{0x89, 'P', 'N', 'G'}, ".png") {
		t.Fatal("PNG 不走占位判断")
	}
}
