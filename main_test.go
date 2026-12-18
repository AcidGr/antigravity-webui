package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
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
	//    and inject the sidecar iframe shim before </head>.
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
		for _, want := range []string{`/favicon.svg`, `/favicon.ico`, `/antigravity-logo.png`, `/apple-touch-icon.png`, `/manifest.webmanifest`, `data-agy-sidecar-iframe-shim`} {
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

func TestSidecarRewriters(t *testing.T) {
	// Set-Cookie path rewriting
	gotCookie := rewriteSidecarSetCookie("agy_sidecar_swarm_swarm_board=abc123; Path=/; HttpOnly; SameSite=Lax", 40805)
	wantCookie := "agy_sidecar_swarm_swarm_board=abc123; Path=/_sidecar_proxy/40805/; HttpOnly; SameSite=Lax"
	if gotCookie != wantCookie {
		t.Fatalf("cookie mismatch:\ngot:  %s\nwant: %s", gotCookie, wantCookie)
	}
	gotNoPath := rewriteSidecarSetCookie("foo=bar; HttpOnly", 40805)
	if gotNoPath != "foo=bar; HttpOnly; Path=/_sidecar_proxy/40805/" {
		t.Fatalf("cookie without path mismatch: %s", gotNoPath)
	}

	// Location redirect rewriting
	if got := rewriteSidecarLocation("/board?a=1", 40805); got != "/_sidecar_proxy/40805/board?a=1" {
		t.Fatalf("relative location mismatch: %s", got)
	}
	if got := rewriteSidecarLocation("http://localhost:40805/board?a=1#top", 40805); got != "/_sidecar_proxy/40805/board?a=1#top" {
		t.Fatalf("loopback location mismatch: %s", got)
	}
	if got := rewriteSidecarLocation("https://example.com/other", 40805); got != "https://example.com/other" {
		t.Fatalf("external location unexpectedly modified: %s", got)
	}

	// HTML attribute & shim rewriting
	rawHTML := `<!DOCTYPE html>
<html>
<head>
  <meta charset="utf-8">
  <script src="/preload.js"></script>
  <link rel="stylesheet" href="https://fonts.googleapis.com/css2?family=Inter">
  <link rel="stylesheet" href="/styles.css">
  <link rel="dns-prefetch" href="//cdn.example.com">
</head>
<body>
  <form action='/api/submit'></form>
  <script src="/app.js"></script>
</body>
</html>`
	rewritten := string(rewriteSidecarHTML([]byte(rawHTML), 40805))
	for _, want := range []string{
		`data-agy-sidecar-shim`,
		`src="/_sidecar_proxy/40805/preload.js"`,
		`href="/_sidecar_proxy/40805/styles.css"`,
		`action='/_sidecar_proxy/40805/api/submit'`,
		`src="/_sidecar_proxy/40805/app.js"`,
		`href="https://fonts.googleapis.com/css2?family=Inter"`,
		`href="//cdn.example.com"`,
	} {
		if !strings.Contains(rewritten, want) {
			t.Fatalf("rewritten sidecar HTML missing %q:\n%s", want, rewritten)
		}
	}
	shimIdx := strings.Index(rewritten, "data-agy-sidecar-shim")
	preloadIdx := strings.Index(rewritten, "/_sidecar_proxy/40805/preload.js")
	if shimIdx < 0 || preloadIdx < 0 || shimIdx > preloadIdx {
		t.Fatalf("expected sidecar shim to be injected before preload.js (shim=%d, preload=%d)", shimIdx, preloadIdx)
	}
}

func TestSidecarProxyEndToEndAndRegistry(t *testing.T) {
	// 1. Start a mock sidecar gateway on 127.0.0.1:<random>
	sidecarSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Host, "localhost:") {
			http.Error(w, "unexpected host: "+r.Host, http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/":
			if r.URL.Query().Get("token") != "secret-tok" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Set-Cookie", "agy_sidecar_swarm_swarm_board=cookie-val; Path=/; HttpOnly; SameSite=Lax")
			_, _ = io.WriteString(w, `<!doctype html><html><head><script src="/preload.js"></script><link rel="stylesheet" href="/styles.css"></head><body>Swarm</body></html>`)
		case "/styles.css":
			c, err := r.Cookie("agy_sidecar_swarm_swarm_board")
			if err != nil || c.Value != "cookie-val" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "text/css")
			_, _ = io.WriteString(w, "body{color:red}")
		case "/api/swarm":
			if r.Method != http.MethodPost || r.Header.Get("X-Sidecar-Token") != "secret-tok" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true}`)
		case "/redirect":
			http.Redirect(w, r, "/board?x=1", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer sidecarSrv.Close()

	sidecarURL, err := url.Parse(sidecarSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	sidecarPort, err := strconv.Atoi(sidecarURL.Port())
	if err != nil {
		t.Fatal(err)
	}

	// 2. Start a mock language_server TLS server exposing SubscribeToSidecars Connect stream
	lsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/exa.language_server_pb.LanguageServerService/SubscribeToSidecars" {
			if r.Header.Get("x-codeium-csrf-token") != "test-csrf" {
				http.Error(w, "bad csrf", http.StatusForbidden)
				return
			}
			payload := fmt.Sprintf(`{"sidecars":[{"sidecarId":"swarm/swarm_board","baseUrl":"http://localhost:%d?token=secret-tok"}]}`, sidecarPort)
			var buf bytes.Buffer
			buf.WriteByte(0)
			var lenBytes [4]byte
			binary.BigEndian.PutUint32(lenBytes[:], uint32(len(payload)))
			buf.Write(lenBytes[:])
			buf.WriteString(payload)
			w.Header().Set("Content-Type", "application/connect+json")
			_, _ = w.Write(buf.Bytes())
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<html><head><title>LS</title></head><body>ok</body></html>`)
	}))
	defer lsSrv.Close()

	lsTarget, err := url.Parse(lsSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	reg := newSidecarPortRegistry(lsTarget, "test-csrf")
	handler := buildProxyHandlerWithSidecars(lsTarget, "test-csrf", reg.IsAllowed)
	proxySrv := httptest.NewServer(handler)
	defer proxySrv.Close()

	noRedirectClient := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// 3. Unauthorized port must be rejected (403 Forbidden) - SSRF guard
	forbResp, err := http.Get(fmt.Sprintf("%s/_sidecar_proxy/%d/", proxySrv.URL, sidecarPort+1))
	if err != nil {
		t.Fatal(err)
	}
	_ = forbResp.Body.Close()
	if forbResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthorized port, got %d", forbResp.StatusCode)
	}

	// 4. Invalid port must return 400 Bad Request
	badResp, err := http.Get(proxySrv.URL + "/_sidecar_proxy/notaport/")
	if err != nil {
		t.Fatal(err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid port, got %d", badResp.StatusCode)
	}

	// 5. Missing trailing slash redirects to trailing slash preserving query params
	redirResp, err := noRedirectClient.Get(fmt.Sprintf("%s/_sidecar_proxy/%d?token=secret-tok", proxySrv.URL, sidecarPort))
	if err != nil {
		t.Fatal(err)
	}
	_ = redirResp.Body.Close()
	if redirResp.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("expected 307 redirect, got %d", redirResp.StatusCode)
	}
	wantRedir := fmt.Sprintf("/_sidecar_proxy/%d/?token=secret-tok", sidecarPort)
	if got := redirResp.Header.Get("Location"); got != wantRedir {
		t.Fatalf("redirect Location=%q want %q", got, wantRedir)
	}

	// 6. Authorized sidecar HTML load rewrites Set-Cookie Path & root-absolute tags & injects shim
	htmlResp, err := http.Get(fmt.Sprintf("%s/_sidecar_proxy/%d/?token=secret-tok&conversationId=abc", proxySrv.URL, sidecarPort))
	if err != nil {
		t.Fatal(err)
	}
	htmlBytes, _ := io.ReadAll(htmlResp.Body)
	_ = htmlResp.Body.Close()
	if htmlResp.StatusCode != http.StatusOK {
		t.Fatalf("sidecar HTML status=%d body=%s", htmlResp.StatusCode, string(htmlBytes))
	}
	scHeader := htmlResp.Header.Get("Set-Cookie")
	wantPathAttr := fmt.Sprintf("Path=/_sidecar_proxy/%d/", sidecarPort)
	if !strings.Contains(scHeader, wantPathAttr) {
		t.Fatalf("Set-Cookie %q missing %q", scHeader, wantPathAttr)
	}
	htmlBody := string(htmlBytes)
	if !strings.Contains(htmlBody, fmt.Sprintf(`src="/_sidecar_proxy/%d/preload.js"`, sidecarPort)) ||
		!strings.Contains(htmlBody, "data-agy-sidecar-shim") {
		t.Fatalf("sidecar HTML not properly rewritten:\n%s", htmlBody)
	}

	// 7. Follow-up subresource request with the cookie succeeds
	cssReq, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, fmt.Sprintf("%s/_sidecar_proxy/%d/styles.css", proxySrv.URL, sidecarPort), nil)
	cssReq.AddCookie(&http.Cookie{Name: "agy_sidecar_swarm_swarm_board", Value: "cookie-val"})
	cssResp, err := http.DefaultClient.Do(cssReq)
	if err != nil {
		t.Fatal(err)
	}
	cssBytes, _ := io.ReadAll(cssResp.Body)
	_ = cssResp.Body.Close()
	if cssResp.StatusCode != http.StatusOK || string(cssBytes) != "body{color:red}" {
		t.Fatalf("subresource failed: status=%d body=%q", cssResp.StatusCode, string(cssBytes))
	}

	// 8. POST API call with X-Sidecar-Token succeeds
	apiReq, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, fmt.Sprintf("%s/_sidecar_proxy/%d/api/swarm", proxySrv.URL, sidecarPort), strings.NewReader(`{}`))
	apiReq.Header.Set("X-Sidecar-Token", "secret-tok")
	apiReq.Header.Set("Origin", proxySrv.URL)
	apiResp, err := http.DefaultClient.Do(apiReq)
	if err != nil {
		t.Fatal(err)
	}
	apiBytes, _ := io.ReadAll(apiResp.Body)
	_ = apiResp.Body.Close()
	if apiResp.StatusCode != http.StatusOK || string(apiBytes) != `{"ok":true}` {
		t.Fatalf("sidecar API POST failed: status=%d body=%q", apiResp.StatusCode, string(apiBytes))
	}

	// 9. Sidecar 302 redirect Location header is rewritten into proxy prefix
	locResp, err := noRedirectClient.Get(fmt.Sprintf("%s/_sidecar_proxy/%d/redirect", proxySrv.URL, sidecarPort))
	if err != nil {
		t.Fatal(err)
	}
	_ = locResp.Body.Close()
	wantLoc := fmt.Sprintf("/_sidecar_proxy/%d/board?x=1", sidecarPort)
	if got := locResp.Header.Get("Location"); got != wantLoc {
		t.Fatalf("sidecar redirect Location=%q want %q", got, wantLoc)
	}
}

func TestResolveBindHostsAndTailscaleRange(t *testing.T) {
	if !isTailscaleIPv4(net.ParseIP("100.64.0.1")) || !isTailscaleIPv4(net.ParseIP("100.127.255.254")) {
		t.Fatalf("expected CGNAT range IPs to match Tailscale IPv4 range")
	}
	for _, nonTS := range []string{"127.0.0.1", "192.168.1.10", "10.0.0.5", "100.63.255.255", "100.128.0.1", "::1"} {
		if isTailscaleIPv4(net.ParseIP(nonTS)) {
			t.Fatalf("expected %s not to match Tailscale IPv4 range", nonTS)
		}
	}

	fakeTS := func() []string { return []string{"100.64.0.10"} }
	emptyTS := func() []string { return nil }

	cases := []struct {
		spec   string
		detect func() []string
		want   []string
	}{
		{"", fakeTS, []string{"0.0.0.0"}},
		{"0.0.0.0", fakeTS, []string{"0.0.0.0"}},
		{"127.0.0.1", fakeTS, []string{"127.0.0.1"}},
		{"tailscale", fakeTS, []string{"127.0.0.1", "100.64.0.10"}},
		{"local, tailscale", fakeTS, []string{"127.0.0.1", "100.64.0.10"}},
		{"127.0.0.1,100.64.0.10,127.0.0.1", fakeTS, []string{"127.0.0.1", "100.64.0.10"}},
		{"tailscale", emptyTS, []string{"127.0.0.1"}},
	}
	for _, tc := range cases {
		got := resolveBindHosts(tc.spec, tc.detect)
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("resolveBindHosts(%q) = %v, want %v", tc.spec, got, tc.want)
		}
	}
}

func TestServesWebUISupportsHTTPAndHTTPS(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><head><script>window.__APP_CONFIG__={}</script></head><body></body></html>`)
	})

	for _, tc := range []struct {
		name   string
		srv    *httptest.Server
		scheme string
	}{
		{"http", httptest.NewServer(handler), "http"},
		{"https", httptest.NewTLSServer(handler), "https"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer tc.srv.Close()
			u, err := url.Parse(tc.srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			port, err := strconv.Atoi(u.Port())
			if err != nil {
				t.Fatal(err)
			}
			if got := servesWebUI(port); got != tc.scheme {
				t.Fatalf("servesWebUI(%d) = %q, want %q", port, got, tc.scheme)
			}
		})
	}
}
