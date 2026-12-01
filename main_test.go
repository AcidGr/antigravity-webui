package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestOfficialIconsAndHTMLSwap(t *testing.T) {
	upstreamHTML := `<!doctype html>
<html>
  <head>
    <title>Antigravity</title>
    <link
      rel="icon"
      type="image/svg+xml"
      href="data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 100 100'><text y='.9em' font-size='90'>🎁</text></svg>"
    />
  </head>
  <body><div id="root"></div></body>
</html>`

	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || strings.HasPrefix(r.URL.Path, "/c/") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, upstreamHTML)
			return
		}
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = io.WriteString(w, "console.log('untouched');")
	}))
	defer upstream.Close()

	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	handler := buildProxyHandler(target, "test-csrf")
	proxySrv := httptest.NewServer(handler)
	defer proxySrv.Close()

	// 1. Check both root HTML and SPA sub-routes swap the placeholder 🎁 icon for official icons
	for _, htmlPath := range []string{"/", "/c/test-conversation-id"} {
		resp, err := http.Get(proxySrv.URL + htmlPath)
		if err != nil {
			t.Fatal(err)
		}
		bodyBytes, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		body := string(bodyBytes)
		if strings.Contains(body, "🎁") {
			t.Fatalf("path %s: expected placeholder gift emoji to be replaced, got: %s", htmlPath, body)
		}
		for _, want := range []string{`/favicon.svg`, `/favicon.ico`, `/antigravity-logo.png`, `/apple-touch-icon.png`, `/manifest.webmanifest`} {
			if !strings.Contains(body, want) {
				t.Fatalf("path %s: missing %s in HTML", htmlPath, want)
			}
		}
	}

	// 2. Check all embedded icon & manifest routes return 200 with non-empty payloads
	routes := map[string]string{
		"/favicon.svg":          "image/svg+xml",
		"/favicon.ico":          "image/x-icon",
		"/apple-touch-icon.png": "image/png",
		"/antigravity-logo.png": "image/png",
		"/manifest.webmanifest": "application/manifest+json",
	}
	for path, wantCT := range routes {
		r, err := http.Get(proxySrv.URL + path)
		if err != nil {
			t.Fatalf("GET %s failed: %v", path, err)
		}
		data, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d", path, r.StatusCode)
		}
		if !strings.Contains(r.Header.Get("Content-Type"), wantCT) {
			t.Fatalf("GET %s content-type=%q want %q", path, r.Header.Get("Content-Type"), wantCT)
		}
		if len(data) == 0 {
			t.Fatalf("GET %s returned empty body", path)
		}
	}

	// 3. Check JS passes through completely untouched
	jsResp, err := http.Get(proxySrv.URL + "/main.js")
	if err != nil {
		t.Fatal(err)
	}
	jsData, _ := io.ReadAll(jsResp.Body)
	_ = jsResp.Body.Close()
	if string(jsData) != "console.log('untouched');" {
		t.Fatalf("JS unexpectedly modified: %q", string(jsData))
	}
}
