package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

//go:embed assets/*
var embeddedAssets embed.FS

var placeholderIconRe = regexp.MustCompile(`(?is)<link\b(?:[^>"']|"[^"]*"|'[^']*')*\brel=["']icon["'](?:[^>"']|"[^"]*"|'[^']*')*/?>`)

const officialIconLinks = `<link rel="icon" type="image/svg+xml" href="/favicon.svg" sizes="any" />
    <link rel="icon" type="image/x-icon" href="/favicon.ico" sizes="48x48" />
    <link rel="icon" type="image/png" href="/antigravity-logo.png" sizes="276x276" />
    <link rel="apple-touch-icon" href="/apple-touch-icon.png" sizes="180x180" />
    <link rel="manifest" href="/manifest.webmanifest" />`

const webManifestJSON = `{
  "name": "Antigravity",
  "short_name": "Antigravity",
  "start_url": "/",
  "display": "standalone",
  "background_color": "#0b0d12",
  "theme_color": "#0b0d12",
  "icons": [
    { "src": "/antigravity-logo.png", "sizes": "276x276", "type": "image/png" },
    { "src": "/apple-touch-icon.png", "sizes": "180x180", "type": "image/png" },
    { "src": "/favicon.svg", "sizes": "any", "type": "image/svg+xml" }
  ]
}
`

func serveIconAsset(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	var assetPath, contentType string
	switch r.URL.Path {
	case "/favicon.svg":
		assetPath, contentType = "assets/favicon.svg", "image/svg+xml; charset=utf-8"
	case "/favicon.ico":
		assetPath, contentType = "assets/favicon.ico", "image/x-icon"
	case "/apple-touch-icon.png", "/apple-touch-icon-precomposed.png":
		assetPath, contentType = "assets/apple-touch-icon.png", "image/png"
	case "/antigravity-logo.png":
		assetPath, contentType = "assets/antigravity-logo.png", "image/png"
	case "/manifest.webmanifest":
		w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, webManifestJSON)
		}
		return true
	default:
		return false
	}

	data, err := embeddedAssets.ReadFile(assetPath)
	if err != nil {
		return false
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
	return true
}

func injectOfficialIconsHTML(html []byte) []byte {
	if placeholderIconRe.Match(html) {
		return placeholderIconRe.ReplaceAll(html, []byte(officialIconLinks))
	}
	lower := bytes.ToLower(html)
	if idx := bytes.Index(lower, []byte("</head>")); idx >= 0 {
		out := make([]byte, 0, len(html)+len(officialIconLinks)+8)
		out = append(out, html[:idx]...)
		out = append(out, '\n')
		out = append(out, []byte(officialIconLinks)...)
		out = append(out, '\n')
		out = append(out, html[idx:]...)
		return out
	}
	return html
}

func isPotentialHTMLRoute(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	p := r.URL.Path
	if p == "/" || p == "/index.html" {
		return true
	}
	if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html") {
		return true
	}
	// SPA routes typically have no file extension in the last path segment.
	lastSeg := p[strings.LastIndex(p, "/")+1:]
	return lastSeg != "" && !strings.Contains(lastSeg, ".")
}

func buildProxyHandler(target *url.URL, csrfToken string) http.Handler {
	// Pure reverse proxy: HTTP/1.1 + WebSocket passthrough + zero-buffer streaming.
	// Only replaces the 🎁 placeholder favicon tag in HTML SPA documents with Google's official Antigravity icons.
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.FlushInterval = -1
	proxy.Transport = &http.Transport{
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: true},
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
	}

	origDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		clientOrigin := strings.TrimSpace(req.Header.Get("Origin"))
		maybeHTML := isPotentialHTMLRoute(req)
		origDirector(req)
		req.Host = target.Host
		req.Header.Set("Origin", target.String())
		req.Header.Set("x-codeium-csrf-token", csrfToken)
		if clientOrigin != "" {
			req.Header.Set("X-Client-Origin-Internal", clientOrigin)
		} else {
			req.Header.Del("X-Client-Origin-Internal")
		}
		if maybeHTML {
			req.Header.Del("Accept-Encoding")
			req.Header.Del("If-None-Match")
			req.Header.Del("If-Modified-Since")
		}
	}
	proxy.ModifyResponse = func(resp *http.Response) error {
		if resp.Request != nil {
			if clientOrigin := resp.Request.Header.Get("X-Client-Origin-Internal"); clientOrigin != "" {
				if resp.Header.Get("Access-Control-Allow-Origin") != "" {
					resp.Header.Set("Access-Control-Allow-Origin", clientOrigin)
				}
			}
			if resp.Request.Method == http.MethodGet &&
				resp.StatusCode == http.StatusOK &&
				strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") &&
				resp.Header.Get("Content-Encoding") == "" {
				body, err := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if err != nil {
					return err
				}
				updated := injectOfficialIconsHTML(body)
				resp.Body = io.NopCloser(bytes.NewReader(updated))
				resp.ContentLength = int64(len(updated))
				resp.Header.Set("Content-Length", strconv.Itoa(len(updated)))
				resp.Header.Del("ETag")
			}
		}
		return nil
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, proxyErr error) {
		if errors.Is(proxyErr, context.Canceled) {
			return
		}
		log.Printf("[proxy] %s %s -> %v", r.Method, r.URL.Path, proxyErr)
		http.Error(w, "Upstream language_server unavailable", http.StatusBadGateway)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveIconAsset(w, r) {
			return
		}
		proxy.ServeHTTP(w, r)
	})
}

const (
	defaultAPIServerURL      = "https://generativelanguage.googleapis.com"
	defaultCloudCodeEndpoint = "https://daily-cloudcode-pa.googleapis.com"
)

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envIntOr(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 65535 {
			return n
		}
	}
	return fallback
}

func newUUIDv4() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("csrf-%d", time.Now().UnixNano())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func readVersionFile(lsBin string) string {
	verFile := filepath.Join(filepath.Dir(lsBin), "version.txt")
	if data, err := os.ReadFile(verFile); err == nil {
		if v := strings.TrimSpace(string(data)); v != "" {
			return v
		}
	}
	return "2.37.0"
}

func writeBrowserShim(shimDir, urlFile string) error {
	if err := os.MkdirAll(shimDir, 0o700); err != nil {
		return err
	}
	_ = os.WriteFile(urlFile, nil, 0o600)

	quoted := "'" + strings.ReplaceAll(urlFile, "'", `'\''`) + "'"
	script := "#!/bin/sh\n" +
		"for arg in \"$@\"; do\n" +
		"  case \"$arg\" in\n" +
		"    http://*|https://*)\n" +
		"      printf '%s\\n' \"$arg\" >> " + quoted + "\n" +
		"      exit 0\n" +
		"      ;;\n" +
		"  esac\n" +
		"done\n"
	return os.WriteFile(filepath.Join(shimDir, "xdg-open"), []byte(script), 0o755)
}

func watchOAuthURLFile(ctx context.Context, urlFile string) {
	seen := 0
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			data, err := os.ReadFile(urlFile)
			if err != nil || len(data) == 0 {
				continue
			}
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			for i := seen; i < len(lines); i++ {
				u := strings.TrimSpace(lines[i])
				if u != "" {
					log.Printf("\n================ Google OAuth 登录链接 ================\n%s\n========================================================", u)
				}
			}
			seen = len(lines)
		}
	}
}

// listeningPortsForPID inspects /proc/<pid>/fd and /proc/net/tcp{,6} (Linux stdlib only).
func listeningPortsForPID(pid int) []int {
	inodes := map[string]struct{}{}
	fdDir := fmt.Sprintf("/proc/%d/fd", pid)
	entries, err := os.ReadDir(fdDir)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		link, err := os.Readlink(filepath.Join(fdDir, e.Name()))
		if err != nil {
			continue
		}
		if strings.HasPrefix(link, "socket:[") && strings.HasSuffix(link, "]") {
			inode := link[len("socket:[") : len(link)-1]
			inodes[inode] = struct{}{}
		}
	}
	if len(inodes) == 0 {
		return nil
	}

	portSet := map[int]struct{}{}
	for _, procNet := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(procNet)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		// Skip header line
		sc.Scan()
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 10 {
				continue
			}
			// 0A == TCP_LISTEN
			if fields[3] != "0A" {
				continue
			}
			if _, ok := inodes[fields[9]]; !ok {
				continue
			}
			addrParts := strings.Split(fields[1], ":")
			if len(addrParts) != 2 {
				continue
			}
			p, err := strconv.ParseInt(addrParts[1], 16, 32)
			if err == nil && p > 0 && p <= 65535 {
				portSet[int(p)] = struct{}{}
			}
		}
		_ = f.Close()
	}

	ports := make([]int, 0, len(portSet))
	for p := range portSet {
		ports = append(ports, p)
	}
	sort.Ints(ports)
	return ports
}

var probeClient = &http.Client{
	Timeout: 2 * time.Second,
	Transport: &http.Transport{
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
		ForceAttemptHTTP2: false,
	},
}

func servesWebUI(port int) bool {
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("https://127.0.0.1:%d/", port), nil)
	if err != nil {
		return false
	}
	req.Header.Set("Accept", "text/html")
	resp, err := probeClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	head, err := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if err != nil {
		return false
	}
	return strings.Contains(string(head), "__APP_CONFIG__")
}

func waitForWebUIPort(ctx context.Context, pid int, lsDone <-chan error) (int, error) {
	deadline := time.NewTimer(45 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case err := <-lsDone:
			return 0, fmt.Errorf("language_server exited before becoming ready: %w", err)
		case <-deadline.C:
			return 0, errors.New("timed out waiting for language_server WebUI port")
		case <-ticker.C:
			for _, p := range listeningPortsForPID(pid) {
				if servesWebUI(p) {
					return p, nil
				}
			}
		}
	}
}

func basicAuthMiddleware(password string, next http.Handler) http.Handler {
	if password == "" {
		return next
	}
	expected := []byte(password)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pass, ok := r.BasicAuth()
		if !ok || subtle.ConstantTimeCompare([]byte(pass), expected) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="Antigravity WebUI"`)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func main() {
	exePath, _ := os.Executable()
	baseDir := filepath.Dir(exePath)
	if wd, err := os.Getwd(); err == nil {
		if _, err := os.Stat(filepath.Join(wd, "bin", "language_server")); err == nil {
			baseDir = wd
		}
	}

	defaultLS := envOr("LS_BIN", filepath.Join(baseDir, "bin", "language_server"))
	port := flag.Int("port", envIntOr("PORT", 20307), "Local HTTP port to listen on")
	bind := flag.String("bind", envOr("HOST", "0.0.0.0"), "Bind address")
	lsBin := flag.String("ls-bin", defaultLS, "Path to official Antigravity language_server binary")
	appDataDir := flag.String("app-data-dir", envOr("AGY_APP_DATA_DIR", "antigravity"), "Antigravity data directory under ~/.gemini (default: antigravity)")
	ideVersion := flag.String("ide-version", envOr("IDE_VERSION", ""), "IDE version reported to language_server")
	password := flag.String("password", envOr("AGY_WEBUI_PASSWORD", ""), "Optional HTTP Basic Auth password")
	flag.Parse()

	absLS, err := filepath.Abs(*lsBin)
	if err != nil {
		log.Fatalf("resolve ls-bin: %v", err)
	}
	if _, err := os.Stat(absLS); err != nil {
		log.Fatalf("language_server not found at %s (run ./scripts/update-ls.sh first)", absLS)
	}

	ver := strings.TrimSpace(*ideVersion)
	if ver == "" {
		ver = readVersionFile(absLS)
	}

	runtimeDir := filepath.Join(filepath.Dir(filepath.Dir(absLS)), ".runtime")
	shimDir := filepath.Join(runtimeDir, "shim")
	oauthURLFile := filepath.Join(runtimeDir, "oauth-url.txt")
	if err := writeBrowserShim(shimDir, oauthURLFile); err != nil {
		log.Fatalf("create browser shim: %v", err)
	}

	csrfToken := newUUIDv4()
	args := []string{
		"--standalone",
		"--override_ide_name", "antigravity",
		"--subclient_type", "hub",
		"--override_ide_version", ver,
		"--override_user_agent_name", "antigravity",
		"--https_server_port", "0",
		"--app_data_dir", *appDataDir,
		"--api_server_url", envOr("AGY_API_SERVER_URL", defaultAPIServerURL),
		"--cloud_code_endpoint", envOr("AGY_CLOUD_CODE_ENDPOINT", defaultCloudCodeEndpoint),
		"--enable_sidecars",
		"--disable_telemetry",
		"--csrf_token", csrfToken,
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	cmd := exec.Command(absLS, args...)
	cmd.Dir = filepath.Dir(absLS)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	env := os.Environ()
	env = append(env, "PATH="+shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Env = env

	lsLogPath := filepath.Join(runtimeDir, "language_server.log")
	if logFile, err := os.OpenFile(lsLogPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
		cmd.Stdout = logFile
		cmd.Stderr = logFile
		defer logFile.Close()
	}

	log.Printf("[antigravity-webui] Launching official language_server (v%s, app_data_dir=%s)...", ver, *appDataDir)
	if err := cmd.Start(); err != nil {
		log.Fatalf("failed to start language_server: %v", err)
	}
	lsPID := cmd.Process.Pid

	terminateLS := func() {
		if cmd.Process != nil {
			_ = syscall.Kill(-lsPID, syscall.SIGTERM)
			time.Sleep(500 * time.Millisecond)
			_ = syscall.Kill(-lsPID, syscall.SIGKILL)
		}
	}
	defer terminateLS()

	lsDone := make(chan error, 1)
	go func() {
		lsDone <- cmd.Wait()
	}()

	go watchOAuthURLFile(ctx, oauthURLFile)

	lsPort, err := waitForWebUIPort(ctx, lsPID, lsDone)
	if err != nil {
		log.Fatalf("language_server startup failed: %v (see %s)", err, lsLogPath)
	}

	target, err := url.Parse(fmt.Sprintf("https://127.0.0.1:%d", lsPort))
	if err != nil {
		log.Fatalf("parse upstream url: %v", err)
	}

	handler := buildProxyHandler(target, csrfToken)

	addr := fmt.Sprintf("%s:%d", *bind, *port)
	srv := &http.Server{
		Addr:              addr,
		Handler:           basicAuthMiddleware(*password, handler),
		ReadHeaderTimeout: 15 * time.Second,
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("listen %s failed: %v", addr, err)
	}

	log.Printf("[antigravity-webui] Official WebUI ready (pure passthrough, zero patches)")
	log.Printf("[antigravity-webui] Upstream: %s (pid=%d)", target.String(), lsPID)
	log.Printf("[antigravity-webui] Listening on http://%s (local: http://127.0.0.1:%d)", addr, *port)
	if *password != "" {
		log.Printf("[antigravity-webui] HTTP Basic Auth enabled")
	}

	srvErr := make(chan error, 1)
	go func() {
		srvErr <- srv.Serve(ln)
	}()

	select {
	case <-ctx.Done():
		log.Printf("[antigravity-webui] Shutting down...")
	case err := <-lsDone:
		log.Printf("[antigravity-webui] language_server exited unexpectedly: %v", err)
	case err := <-srvErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("[antigravity-webui] HTTP server error: %v", err)
		}
	}

	shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer shutCancel()
	_ = srv.Shutdown(shutCtx)
}
