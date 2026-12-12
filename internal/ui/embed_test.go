package ui

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestEmbeddedUIHandlerServesAssetsAndHeaders(t *testing.T) {
	srv := httptest.NewServer(Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", got)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Fatalf("unexpected CSP = %q", csp)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	html := string(body)
	if !strings.Contains(html, `<div id="root"></div>`) {
		t.Fatalf("index.html appears to be a placeholder: %s", html)
	}

	re := regexp.MustCompile(`(?:src|href)="(/assets/[^"]+)"`)
	matches := re.FindAllStringSubmatch(html, -1)
	if len(matches) == 0 {
		t.Fatalf("no /assets/ references found in index.html: %s", html)
	}

	var jsText, cssText string
	for _, m := range matches {
		assetPath := m[1]
		aresp, err := http.Get(srv.URL + assetPath)
		if err != nil {
			t.Fatalf("GET %s: %v", assetPath, err)
		}
		data, err := io.ReadAll(aresp.Body)
		aresp.Body.Close()
		if err != nil {
			t.Fatalf("read %s: %v", assetPath, err)
		}
		if aresp.StatusCode != http.StatusOK || len(data) < 1024 {
			t.Fatalf("asset %s status=%d bytes=%d", assetPath, aresp.StatusCode, len(data))
		}
		if strings.HasSuffix(assetPath, ".js") {
			jsText = string(data)
		} else if strings.HasSuffix(assetPath, ".css") {
			cssText = string(data)
		}
	}

	for _, theme := range []string{"ocean", "aurora", "mist", "glacier", "nebula"} {
		if !strings.Contains(cssText, theme) {
			t.Errorf("embedded CSS missing theme %q", theme)
		}
	}
	for _, marker := range []string{"编程工具接入", "模型服务", "设备与网络", "用量与日志", "系统设置", "全链路就绪"} {
		if !strings.Contains(jsText, marker) {
			t.Errorf("embedded JS missing redesigned UI label %q", marker)
		}
	}
}
