package hub

import (
	"strings"
	"testing"
	"unicode"
)

// TestBridgeGeminiVerifyMessage pins the extension-facing wording: a stored-but-unverified
// Gemini cookie must never surface the engine's raw Chinese verdict, and the sentence must
// say the cookie was saved plus what to do next.
func TestBridgeGeminiVerifyMessage(t *testing.T) {
	cases := []struct {
		name   string
		detail string
		want   []string
		deny   []string
	}{
		{
			name:   "cjk only detail is translated, not leaked",
			detail: "拿不到出口",
			want:   []string{"Đã lưu cookie", "proxy"},
			deny:   []string{"拿不到出口", "出口"},
		},
		{
			name:   "cjk detail keeps its ascii diagnostic",
			detail: "检测失败：dial tcp 10.0.0.1:8080: connect: connection refused",
			want:   []string{"Đã lưu cookie", "dial tcp 10.0.0.1:8080"},
			deny:   []string{"检测失败"},
		},		{
			name:   "login redirect",
			detail: "cookie 无效：被重定向到登录页",
			want:   []string{"Đã lưu cookie", "chuyển hướng về trang đăng nhập"},
			deny:   []string{"无效", "登录"},
		},
		{
			name:   "rate limited exit",
			detail: "出口被上游限流，换个代理再试（不是 cookie 的问题）",
			want:   []string{"Đã lưu cookie", "/sorry"},
			deny:   []string{"限流"},
		},
		{
			name:   "missing osid",
			detail: "cookie 缺 OSID：gemini.google.com 现在要求这一项，请在 gemini.google.com 页面重新导出",
			want:   []string{"Đã lưu cookie", "thiếu OSID"},
			deny:   []string{"缺 OSID"},
		},
		{
			name:   "authuser slot redirect",
			detail: "账号序号无效：gemini.google.com 把请求弹回了默认号 /app，说明这串 cookie 里没有 /u/N 这一档；请换正确的账号序号（/u/0 … /u/9）或改用默认号导入",
			want:   []string{"Đã lưu cookie", "/u/0", "/u/N"},
			deny:   []string{"账号序号", "无效"},
		},
		{
			name:   "anonymous session",
			detail: "cookie 已失效：页面能打开但没有登录态，请求会被当匿名处理",
			want:   []string{"Đã lưu cookie", "không còn phiên đăng nhập"},
			deny:   []string{"没有登录态"},
		},
		{
			name:   "unknown verdict keeps detail",
			detail: "检测失败：dial tcp 10.0.0.1:443",
			want:   []string{"Đã lưu cookie", "dial tcp 10.0.0.1:443"},
			deny:   []string{},
		},
		{
			name:   "empty verdict",
			detail: "   ",
			want:   []string{"Đã lưu cookie", "chưa xác thực được"},
			deny:   []string{},
		},
	}
	for _, tc := range cases {
		got := bridgeGeminiVerifyMessage(tc.detail)
		for _, want := range tc.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: %q does not contain %q", tc.name, got, want)
			}
		}
		for _, deny := range tc.deny {
			if strings.Contains(got, deny) {
				t.Errorf("%s: %q still contains raw engine text %q", tc.name, got, deny)
			}
		}
		for _, r := range got {
			if unicode.Is(unicode.Han, r) {
				t.Errorf("%s: %q still contains Han characters", tc.name, got)
				break
			}
		}
	}
}
