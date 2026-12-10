package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	authMethodPaste   = "paste"
	authMethodBrowser = "browser"
	authMethodSSO     = "sso"

	browserEngineChromium = "chromium"
	browserEngineFirefox  = "firefox"

	defaultBrowserAuthTimeout = 5 * time.Minute
	handoffCodeAlphabet       = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	deepSeekChatURL           = "https://chat.deepseek.com"
	cdpCaptureExpr            = `(() => { if (window.location.origin !== 'https://chat.deepseek.com') return ''; const p = window.location.pathname || ''; if (p.startsWith('/sign_in') || p.startsWith('/login')) return ''; return localStorage.getItem('userToken') || ''; })()`
)

var (
	errCallbackPending    = errors.New("waiting for browser login to complete — finish signing in on chat.deepseek.com first")
	errInvalidHandoffCode = errors.New("invalid security code — check the code shown in your browser")
	errBrowserAuthExpired = errors.New("browser login session expired or canceled — press enter to retry")
	errNoSupportedBrowser = errors.New("automatic browser login requires Chrome, Chromium, Edge, Brave, Vivaldi, Opera, Arc, Thorium, Firefox, LibreWolf, Waterfox, or Zen (press tab for Paste Token)")
	errNoChromiumBrowser  = errNoSupportedBrowser
)

// openBrowser launches the system default browser for rawURL. It is a package
// var so tests can stub browser launching without spawning external commands.
var openBrowser = defaultOpenBrowser

// findChromiumBrowser locates a Chromium-based browser executable on the host.
// It is a package var so tests can stub browser discovery.
var findChromiumBrowser = defaultFindChromiumBrowser

// findFirefoxBrowser locates a Firefox/Gecko browser executable on the host.
// It is a package var so tests can stub browser discovery.
var findFirefoxBrowser = defaultFindFirefoxBrowser

// detectDefaultBrowser inspects OS settings to determine whether the user's
// default web browser is "firefox", "chromium", or "" (unknown).
var detectDefaultBrowser = defaultDetectDefaultBrowser

// launchChromiumBrowser launches a Chromium-based browser with remote debugging
// enabled for CDP token capture. It is a package var so tests can stub launching.
var launchChromiumBrowser = defaultLaunchChromiumBrowser

// launchFirefoxBrowser launches a Firefox-based browser with WebDriver BiDi
// enabled for token capture. It is a package var so tests can stub launching.
var launchFirefoxBrowser = defaultLaunchFirefoxBrowser

func defaultOpenBrowser(rawURL string) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("invalid browser URL %q", rawURL)
	}

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", parsed.String())
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", parsed.String())
	default:
		cmd = exec.Command("xdg-open", parsed.String())
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}

func isRegularFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func defaultFindChromiumBrowser() string {
	var pathNames []string
	var absPaths []string

	switch runtime.GOOS {
	case "darwin":
		pathNames = []string{
			"google-chrome",
			"chromium",
			"microsoft-edge",
			"brave-browser",
			"vivaldi",
			"opera",
			"arc",
			"thorium",
		}
		bundleSuffixes := []string{
			"Google Chrome.app/Contents/MacOS/Google Chrome",
			"Chromium.app/Contents/MacOS/Chromium",
			"Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"Brave Browser.app/Contents/MacOS/Brave Browser",
			"Vivaldi.app/Contents/MacOS/Vivaldi",
			"Opera.app/Contents/MacOS/Opera",
			"Arc.app/Contents/MacOS/Arc",
			"Thorium.app/Contents/MacOS/Thorium",
		}
		for _, suffix := range bundleSuffixes {
			absPaths = append(absPaths, filepath.Join("/Applications", suffix))
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			for _, suffix := range bundleSuffixes {
				absPaths = append(absPaths, filepath.Join(home, "Applications", suffix))
			}
		}
	case "windows":
		pathNames = []string{
			"chrome.exe",
			"msedge.exe",
			"brave.exe",
			"chromium.exe",
			"vivaldi.exe",
			"opera.exe",
			"arc.exe",
			"thorium.exe",
			"chrome",
			"msedge",
			"brave",
			"vivaldi",
			"opera",
			"arc",
			"thorium",
		}
		relPaths := []string{
			`Google\Chrome\Application\chrome.exe`,
			`Chromium\Application\chrome.exe`,
			`Microsoft\Edge\Application\msedge.exe`,
			`BraveSoftware\Brave-Browser\Application\brave.exe`,
			`Vivaldi\Application\vivaldi.exe`,
			`Programs\Opera\opera.exe`,
			`Thorium\Application\thorium.exe`,
			`The Browser Company\Arc\Application\Arc.exe`,
			`Microsoft\WindowsApps\Arc.exe`,
		}
		for _, envKey := range []string{"PROGRAMFILES", "PROGRAMFILES(X86)", "LOCALAPPDATA"} {
			if base := strings.TrimSpace(os.Getenv(envKey)); base != "" {
				for _, rel := range relPaths {
					absPaths = append(absPaths, filepath.Join(base, rel))
				}
			}
		}
	default:
		pathNames = []string{
			"google-chrome",
			"google-chrome-stable",
			"chromium",
			"chromium-browser",
			"microsoft-edge",
			"microsoft-edge-stable",
			"brave-browser",
			"brave",
			"vivaldi",
			"vivaldi-stable",
			"opera",
			"thorium-browser",
			"thorium",
			"arc",
		}
		absPaths = []string{
			"/usr/bin/google-chrome",
			"/usr/bin/google-chrome-stable",
			"/usr/bin/chromium",
			"/usr/bin/chromium-browser",
			"/snap/bin/chromium",
			"/usr/bin/microsoft-edge",
			"/usr/bin/brave-browser",
			"/usr/bin/vivaldi",
			"/usr/bin/opera",
			"/usr/bin/thorium-browser",
			"/usr/bin/thorium",
			"/opt/thorium/thorium",
			"/var/lib/flatpak/exports/bin/com.google.Chrome",
			"/var/lib/flatpak/exports/bin/org.chromium.Chromium",
			"/var/lib/flatpak/exports/bin/com.microsoft.Edge",
			"/var/lib/flatpak/exports/bin/com.brave.Browser",
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			flatpakIDs := []string{
				"com.google.Chrome",
				"org.chromium.Chromium",
				"com.microsoft.Edge",
				"com.brave.Browser",
			}
			for _, id := range flatpakIDs {
				absPaths = append(absPaths, filepath.Join(home, ".local", "share", "flatpak", "exports", "bin", id))
			}
		}
	}

	for _, name := range pathNames {
		if resolved, err := exec.LookPath(name); err == nil && isRegularFile(resolved) {
			return resolved
		}
	}
	for _, candidate := range absPaths {
		if isRegularFile(candidate) {
			return candidate
		}
	}
	return ""
}

func defaultFindFirefoxBrowser() string {
	var pathNames []string
	var absPaths []string

	switch runtime.GOOS {
	case "darwin":
		pathNames = []string{
			"firefox",
			"firefox-developer-edition",
			"firefox-nightly",
			"librewolf",
			"waterfox",
			"zen",
		}
		bundleSuffixes := []string{
			"Firefox.app/Contents/MacOS/firefox",
			"Firefox Developer Edition.app/Contents/MacOS/firefox",
			"Firefox Nightly.app/Contents/MacOS/firefox",
			"LibreWolf.app/Contents/MacOS/librewolf",
			"Waterfox.app/Contents/MacOS/waterfox",
			"Zen Browser.app/Contents/MacOS/zen",
			"Zen.app/Contents/MacOS/zen",
		}
		for _, suffix := range bundleSuffixes {
			absPaths = append(absPaths, filepath.Join("/Applications", suffix))
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			for _, suffix := range bundleSuffixes {
				absPaths = append(absPaths, filepath.Join(home, "Applications", suffix))
			}
		}
	case "windows":
		pathNames = []string{
			"firefox.exe",
			"librewolf.exe",
			"waterfox.exe",
			"zen.exe",
			"firefox",
			"librewolf",
			"waterfox",
			"zen",
		}
		relPaths := []string{
			`Mozilla Firefox\firefox.exe`,
			`Firefox Developer Edition\firefox.exe`,
			`Firefox Nightly\firefox.exe`,
			`LibreWolf\librewolf.exe`,
			`Waterfox\waterfox.exe`,
			`Zen Browser\zen.exe`,
		}
		for _, envKey := range []string{"PROGRAMFILES", "PROGRAMFILES(X86)", "LOCALAPPDATA"} {
			if base := strings.TrimSpace(os.Getenv(envKey)); base != "" {
				for _, rel := range relPaths {
					absPaths = append(absPaths, filepath.Join(base, rel))
				}
			}
		}
	default:
		pathNames = []string{
			"firefox",
			"firefox-esr",
			"firefox-developer-edition",
			"firefox-nightly",
			"librewolf",
			"waterfox",
			"zen",
			"zen-browser",
		}
		absPaths = []string{
			"/usr/bin/firefox",
			"/usr/bin/firefox-esr",
			"/usr/bin/firefox-developer-edition",
			"/usr/bin/firefox-nightly",
			"/usr/bin/librewolf",
			"/usr/bin/waterfox",
			"/usr/bin/zen",
			"/usr/bin/zen-browser",
			"/snap/bin/firefox",
			"/var/lib/flatpak/exports/bin/org.mozilla.firefox",
			"/var/lib/flatpak/exports/bin/io.gitlab.librewolf-community",
			"/var/lib/flatpak/exports/bin/net.waterfox.waterfox",
			"/var/lib/flatpak/exports/bin/app.zen_browser.zen",
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			flatpakIDs := []string{
				"org.mozilla.firefox",
				"io.gitlab.librewolf-community",
				"net.waterfox.waterfox",
				"app.zen_browser.zen",
			}
			for _, id := range flatpakIDs {
				absPaths = append(absPaths, filepath.Join(home, ".local", "share", "flatpak", "exports", "bin", id))
			}
		}
	}

	for _, name := range pathNames {
		if resolved, err := exec.LookPath(name); err == nil && isRegularFile(resolved) {
			return resolved
		}
	}
	for _, candidate := range absPaths {
		if isRegularFile(candidate) {
			return candidate
		}
	}
	return ""
}

func classifyBrowserIdentifier(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	for _, token := range []string{"firefox", "librewolf", "waterfox", "zen"} {
		if strings.Contains(s, token) {
			return browserEngineFirefox
		}
	}
	for _, token := range []string{
		"chrome", "chromium", "brave", "edge", "msedge",
		"vivaldi", "opera", "arc", "thorium", "company.thebrowser.browser",
	} {
		if strings.Contains(s, token) {
			return browserEngineChromium
		}
	}
	return ""
}

func defaultDetectDefaultBrowser() string {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()

	switch runtime.GOOS {
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return ""
		}
		plistPath := filepath.Join(home, "Library", "Preferences", "com.apple.LaunchServices", "com.apple.launchservices.secure.plist")
		out, err := exec.CommandContext(ctx, "plutil", "-convert", "json", "-o", "-", plistPath).Output()
		if err != nil {
			return ""
		}
		var parsed struct {
			LSHandlers []struct {
				URLScheme  string `json:"LSHandlerURLScheme"`
				RoleAll    string `json:"LSHandlerRoleAll"`
				RoleViewer string `json:"LSHandlerRoleViewer"`
			} `json:"LSHandlers"`
		}
		if err := json.Unmarshal(out, &parsed); err != nil {
			return ""
		}
		for _, scheme := range []string{"https", "http"} {
			for _, h := range parsed.LSHandlers {
				if !strings.EqualFold(h.URLScheme, scheme) {
					continue
				}
				if engine := classifyBrowserIdentifier(h.RoleAll); engine != "" {
					return engine
				}
				if engine := classifyBrowserIdentifier(h.RoleViewer); engine != "" {
					return engine
				}
			}
		}
		return ""
	case "windows":
		out, err := exec.CommandContext(
			ctx,
			"reg",
			"query",
			`HKCU\Software\Microsoft\Windows\Shell\Associations\UrlAssociations\https\UserChoice`,
			"/v",
			"ProgId",
		).Output()
		if err != nil {
			return ""
		}
		for _, line := range strings.Split(string(out), "\n") {
			if strings.Contains(line, "ProgId") {
				if engine := classifyBrowserIdentifier(line); engine != "" {
					return engine
				}
			}
		}
		return ""
	default:
		out, err := exec.CommandContext(ctx, "xdg-settings", "get", "default-web-browser").Output()
		if err != nil {
			return ""
		}
		return classifyBrowserIdentifier(string(out))
	}
}

func normalizeAuthMethod(method string) string {
	switch strings.ToLower(strings.TrimSpace(method)) {
	case authMethodBrowser:
		return authMethodBrowser
	case authMethodSSO:
		return authMethodSSO
	case authMethodPaste:
		return authMethodPaste
	default:
		return ""
	}
}

func loadAuthMethod() string {
	return loadAuthMethodAt(authMethodPath())
}

func loadAuthMethodAt(path string) string {
	if method := normalizeAuthMethod(os.Getenv("DEEPSEEK_AUTH_METHOD")); method != "" {
		return method
	}
	data, err := os.ReadFile(path)
	if err == nil {
		if method := normalizeAuthMethod(string(data)); method != "" {
			return method
		}
	}
	return authMethodPaste
}

func saveAuthMethod(method string) error {
	return saveAuthMethodAt(authMethodPath(), method)
}

func saveAuthMethodAt(path, method string) error {
	normalized := normalizeAuthMethod(method)
	if normalized == "" {
		return fmt.Errorf("invalid auth method %q", method)
	}
	return writePrivateFile(path, normalized+"\n")
}

func generateAuthState() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func generateCodeSalt() ([]byte, error) {
	salt := make([]byte, 32)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	return salt, nil
}

func generateHandoffCode() (string, error) {
	max := big.NewInt(int64(len(handoffCodeAlphabet)))
	var buf [12]byte
	for i := range buf {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		buf[i] = handoffCodeAlphabet[n.Int64()]
	}
	return "DS-" + string(buf[:4]) + "-" + string(buf[4:8]) + "-" + string(buf[8:12]), nil
}

func canonicalSecurityCode(s string) string {
	return strings.ToUpper(strings.TrimSpace(s))
}

func hashSecurityCode(salt []byte, code string) [32]byte {
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte(canonicalSecurityCode(code)))
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func looksLikeHandoffCode(s string) bool {
	s = canonicalSecurityCode(s)
	isAlnum := func(b byte) bool {
		return (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
	}
	isGroup := func(part string) bool {
		if len(part) != 4 {
			return false
		}
		for i := 0; i < len(part); i++ {
			if !isAlnum(part[i]) {
				return false
			}
		}
		return true
	}
	if !strings.HasPrefix(s, "DS-") {
		return false
	}
	parts := strings.Split(s[3:], "-")
	if len(parts) != 2 && len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if !isGroup(p) {
			return false
		}
	}
	return true
}

func isLoopbackHost(hostPort string) bool {
	h := strings.TrimSpace(hostPort)
	if stripped, _, err := net.SplitHostPort(h); err == nil {
		h = stripped
	}
	h = strings.Trim(h, "[]")
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// -----------------------------------------------------------------------------
// Browser process launchers + minimal RFC 6455 WebSocket + CDP / BiDi clients
// -----------------------------------------------------------------------------

type browserProc struct {
	cdpHTTPBase string
	cdpWSURL    string
	bidiWSURL   string
	userDataDir string
	waitCh      chan struct{}
	closeFn     func() error
	cleanupOnce sync.Once
}

type chromiumProcess = browserProc

func (p *browserProc) Close() error {
	if p == nil {
		return nil
	}
	var err error
	p.cleanupOnce.Do(func() {
		if p.closeFn != nil {
			err = p.closeFn()
		}
		if p.userDataDir != "" {
			if rmErr := os.RemoveAll(p.userDataDir); err == nil {
				err = rmErr
			}
		}
	})
	return err
}

func parseDevToolsActivePort(raw string) (int, bool) {
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		port, err := strconv.Atoi(line)
		if err != nil || port <= 0 || port > 65535 {
			return 0, false
		}
		return port, true
	}
	return 0, false
}

func parseDevToolsStderrLine(line string) (int, bool) {
	const prefix = "DevTools listening on "
	idx := strings.Index(line, prefix)
	if idx == -1 {
		return 0, false
	}
	rawURL := strings.TrimSpace(line[idx+len(prefix):])
	if fields := strings.Fields(rawURL); len(fields) > 0 {
		rawURL = fields[0]
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || !isLoopbackHost(u.Host) {
		return 0, false
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port <= 0 || port > 65535 {
		return 0, false
	}
	return port, true
}

func parseBiDiStderrLine(line string) (string, bool) {
	const prefix = "WebDriver BiDi listening on "
	idx := strings.Index(line, prefix)
	if idx == -1 {
		return "", false
	}
	rawURL := strings.TrimSpace(line[idx+len(prefix):])
	if fields := strings.Fields(rawURL); len(fields) > 0 {
		rawURL = fields[0]
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || !isLoopbackHost(u.Host) {
		return "", false
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/session"
	}
	return u.String(), true
}

func defaultLaunchChromiumBrowser(ctx context.Context, browserPath, targetURL string) (*browserProc, error) {
	if browserPath == "" {
		return nil, errors.New("no Chromium browser path")
	}
	userDataDir, err := os.MkdirTemp("", "deepseek-tui-cdp-*")
	if err != nil {
		return nil, err
	}

	args := []string{
		"--remote-debugging-port=0",
		"--user-data-dir=" + userDataDir,
		"--no-first-run",
		"--no-default-browser-check",
		targetURL,
	}
	cmd := exec.Command(browserPath, args...)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = os.RemoveAll(userDataDir)
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(userDataDir)
		return nil, err
	}

	waitCh := make(chan struct{})
	portCh := make(chan int, 1)

	go func() {
		defer close(waitCh)
		scanner := bufio.NewScanner(stderr)
		scanner.Buffer(make([]byte, 0, 4096), 64*1024)
		for scanner.Scan() {
			if port, ok := parseDevToolsStderrLine(scanner.Text()); ok {
				select {
				case portCh <- port:
				default:
				}
			}
		}
		_, _ = io.Copy(io.Discard, stderr)
		_ = cmd.Wait()
	}()

	proc := &browserProc{
		userDataDir: userDataDir,
		waitCh:      waitCh,
		closeFn: func() error {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			select {
			case <-waitCh:
			case <-time.After(2 * time.Second):
			}
			return nil
		},
	}

	activePortPath := filepath.Join(userDataDir, "DevToolsActivePort")
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	for {
		if data, readErr := os.ReadFile(activePortPath); readErr == nil {
			if port, ok := parseDevToolsActivePort(string(data)); ok {
				proc.cdpHTTPBase = fmt.Sprintf("http://127.0.0.1:%d", port)
				return proc, nil
			}
		}

		select {
		case port := <-portCh:
			proc.cdpHTTPBase = fmt.Sprintf("http://127.0.0.1:%d", port)
			return proc, nil
		case <-waitCh:
			_ = proc.Close()
			return nil, errors.New("chromium exited before exposing CDP port")
		case <-ctx.Done():
			_ = proc.Close()
			return nil, ctx.Err()
		case <-deadline.C:
			_ = proc.Close()
			return nil, errors.New("timed out waiting for chromium CDP endpoint")
		case <-ticker.C:
		}
	}
}

func defaultLaunchFirefoxBrowser(ctx context.Context, browserPath, targetURL string) (*browserProc, error) {
	if browserPath == "" {
		return nil, errors.New("no Firefox browser path")
	}
	userDataDir, err := os.MkdirTemp("", "deepseek-tui-ff-*")
	if err != nil {
		return nil, err
	}

	args := []string{
		"--no-remote",
		"-profile", userDataDir,
		"--remote-debugging-port", "0",
		targetURL,
	}
	cmd := exec.Command(browserPath, args...)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = os.RemoveAll(userDataDir)
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(userDataDir)
		return nil, err
	}

	waitCh := make(chan struct{})
	wsCh := make(chan string, 1)

	go func() {
		defer close(waitCh)
		scanner := bufio.NewScanner(stderr)
		scanner.Buffer(make([]byte, 0, 4096), 64*1024)
		for scanner.Scan() {
			if wsURL, ok := parseBiDiStderrLine(scanner.Text()); ok {
				select {
				case wsCh <- wsURL:
				default:
				}
			}
		}
		_, _ = io.Copy(io.Discard, stderr)
		_ = cmd.Wait()
	}()

	proc := &browserProc{
		userDataDir: userDataDir,
		waitCh:      waitCh,
		closeFn: func() error {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			select {
			case <-waitCh:
			case <-time.After(2 * time.Second):
			}
			return nil
		},
	}

	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()

	select {
	case wsURL := <-wsCh:
		proc.bidiWSURL = wsURL
		return proc, nil
	case <-waitCh:
		_ = proc.Close()
		return nil, errors.New("firefox exited before exposing WebDriver BiDi endpoint")
	case <-ctx.Done():
		_ = proc.Close()
		return nil, ctx.Err()
	case <-deadline.C:
		_ = proc.Close()
		return nil, errors.New("timed out waiting for firefox WebDriver BiDi endpoint")
	}
}

func isSignedInDeepSeekURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "chat.deepseek.com") {
		return false
	}
	p := u.Path
	return !strings.HasPrefix(p, "/sign_in") && !strings.HasPrefix(p, "/login")
}

type cdpTarget struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

func fetchCDPPageWSURL(ctx context.Context, httpBase string) (string, error) {
	u, err := url.Parse(httpBase)
	if err != nil || u.Scheme != "http" || !isLoopbackHost(u.Host) {
		return "", fmt.Errorf("invalid loopback CDP base %q", httpBase)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(httpBase, "/")+"/json/list", nil)
	if err != nil {
		return "", err
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("CDP /json/list status %d", resp.StatusCode)
	}

	var targets []cdpTarget
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&targets); err != nil {
		return "", err
	}

	var deepSeekSignIn string
	var deepSeekAny string
	var fallback string
	for _, t := range targets {
		if t.Type != "page" || t.WebSocketDebuggerURL == "" {
			continue
		}
		wsURL, parseErr := url.Parse(t.WebSocketDebuggerURL)
		if parseErr != nil || (wsURL.Scheme != "ws" && wsURL.Scheme != "wss") || !isLoopbackHost(wsURL.Host) {
			continue
		}
		if isSignedInDeepSeekURL(t.URL) {
			return t.WebSocketDebuggerURL, nil
		}
		targetURL, targetErr := url.Parse(t.URL)
		if targetErr == nil && targetURL.Scheme == "https" && strings.EqualFold(targetURL.Host, "chat.deepseek.com") {
			if deepSeekSignIn == "" {
				deepSeekSignIn = t.WebSocketDebuggerURL
			}
			continue
		}
		if strings.Contains(strings.ToLower(t.URL), "deepseek.com") && deepSeekAny == "" {
			deepSeekAny = t.WebSocketDebuggerURL
		}
		if fallback == "" {
			fallback = t.WebSocketDebuggerURL
		}
	}
	switch {
	case deepSeekSignIn != "":
		return deepSeekSignIn, nil
	case deepSeekAny != "":
		return deepSeekAny, nil
	case fallback != "":
		return fallback, nil
	default:
		return "", errors.New("no CDP page target ready")
	}
}

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

type wsConn struct {
	conn    net.Conn
	br      *bufio.Reader
	writeMu sync.Mutex
}

func dialWS(ctx context.Context, rawURL string) (*wsConn, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || !isLoopbackHost(u.Host) {
		return nil, fmt.Errorf("invalid loopback WebSocket URL %q", rawURL)
	}

	hostPort := u.Host
	if _, _, splitErr := net.SplitHostPort(hostPort); splitErr != nil {
		if u.Scheme == "wss" {
			hostPort = net.JoinHostPort(hostPort, "443")
		} else {
			hostPort = net.JoinHostPort(hostPort, "80")
		}
	}

	dialer := &net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", hostPort)
	if err != nil {
		return nil, err
	}

	var keyBytes [16]byte
	if _, err := rand.Read(keyBytes[:]); err != nil {
		_ = conn.Close()
		return nil, err
	}
	secKey := base64.StdEncoding.EncodeToString(keyBytes[:])

	path := u.RequestURI()
	if path == "" {
		path = "/"
	}
	reqText := fmt.Sprintf(
		"GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		path, u.Host, secKey,
	)

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	}
	if _, err := io.WriteString(conn, reqText); err != nil {
		_ = conn.Close()
		return nil, err
	}

	br := bufio.NewReader(conn)
	dummyReq, _ := http.NewRequest(http.MethodGet, "http://"+u.Host+path, nil)
	resp, err := http.ReadResponse(br, dummyReq)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = resp.Body.Close()
	_ = conn.SetDeadline(time.Time{})

	if resp.StatusCode != http.StatusSwitchingProtocols || !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") {
		_ = conn.Close()
		return nil, fmt.Errorf("websocket upgrade failed: status %d", resp.StatusCode)
	}

	sum := sha1.Sum([]byte(secKey + wsGUID))
	wantAccept := base64.StdEncoding.EncodeToString(sum[:])
	if resp.Header.Get("Sec-WebSocket-Accept") != wantAccept {
		_ = conn.Close()
		return nil, errors.New("websocket Sec-WebSocket-Accept mismatch")
	}

	return &wsConn{conn: conn, br: br}, nil
}

func (w *wsConn) writeFrame(opcode byte, payload []byte) error {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()

	var hdr [14]byte
	hdr[0] = 0x80 | (opcode & 0x0f)
	n := len(payload)
	idx := 2
	switch {
	case n <= 125:
		hdr[1] = 0x80 | byte(n)
	case n <= 65535:
		hdr[1] = 0x80 | 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		idx = 4
	default:
		hdr[1] = 0x80 | 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		idx = 10
	}

	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	copy(hdr[idx:idx+4], mask[:])
	idx += 4

	frame := make([]byte, idx+n)
	copy(frame[:idx], hdr[:idx])
	for i := 0; i < n; i++ {
		frame[idx+i] = payload[i] ^ mask[i%4]
	}

	_, err := w.conn.Write(frame)
	return err
}

func (w *wsConn) writeText(data []byte) error {
	return w.writeFrame(0x1, data)
}

func (w *wsConn) readMessage() ([]byte, error) {
	var msgBuf bytes.Buffer
	const maxFrameLen = 16 << 20

	for {
		var hdr [2]byte
		if _, err := io.ReadFull(w.br, hdr[:]); err != nil {
			return nil, err
		}
		fin := hdr[0]&0x80 != 0
		opcode := hdr[0] & 0x0f
		masked := hdr[1]&0x80 != 0
		length := uint64(hdr[1] & 0x7f)

		switch length {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(w.br, ext[:]); err != nil {
				return nil, err
			}
			length = uint64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(w.br, ext[:]); err != nil {
				return nil, err
			}
			length = binary.BigEndian.Uint64(ext[:])
		}
		if length > maxFrameLen || uint64(msgBuf.Len())+length > maxFrameLen {
			return nil, errors.New("websocket frame too large")
		}

		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(w.br, mask[:]); err != nil {
				return nil, err
			}
		}

		payload := make([]byte, int(length))
		if _, err := io.ReadFull(w.br, payload); err != nil {
			return nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}

		switch opcode {
		case 0x8: // Close
			_ = w.writeFrame(0x8, nil)
			return nil, io.EOF
		case 0x9: // Ping
			_ = w.writeFrame(0xA, payload)
			continue
		case 0xA: // Pong
			continue
		case 0x0, 0x1, 0x2:
			msgBuf.Write(payload)
			if fin {
				return msgBuf.Bytes(), nil
			}
		default:
			return nil, fmt.Errorf("unsupported websocket opcode %d", opcode)
		}
	}
}

func (w *wsConn) Close() error {
	_ = w.writeFrame(0x8, nil)
	return w.conn.Close()
}

type cdpMessage struct {
	ID     *int64          `json:"id,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *cdpRPCError    `json:"error,omitempty"`
}

type cdpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type cdpClient struct {
	ws        *wsConn
	mu        sync.Mutex
	nextID    int64
	pending   map[int64]chan cdpMessage
	closed    bool
	done      chan struct{}
	closeOnce sync.Once
}

func dialCDP(ctx context.Context, wsURL string) (*cdpClient, error) {
	ws, err := dialWS(ctx, wsURL)
	if err != nil {
		return nil, err
	}
	c := &cdpClient{
		ws:      ws,
		pending: make(map[int64]chan cdpMessage),
		done:    make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

func (c *cdpClient) readLoop() {
	defer c.Close()
	for {
		raw, err := c.ws.readMessage()
		if err != nil {
			return
		}
		var msg cdpMessage
		if err := json.Unmarshal(raw, &msg); err != nil || msg.ID == nil {
			continue
		}
		c.mu.Lock()
		ch := c.pending[*msg.ID]
		if ch != nil {
			delete(c.pending, *msg.ID)
		}
		c.mu.Unlock()
		if ch != nil {
			ch <- msg
		}
	}
}

func (c *cdpClient) Call(ctx context.Context, method string, params any, resultOut any) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("cdp client closed")
	}
	c.nextID++
	id := c.nextID
	ch := make(chan cdpMessage, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	reqBody, err := json.Marshal(struct {
		ID     int64  `json:"id"`
		Method string `json:"method"`
		Params any    `json:"params,omitempty"`
	}{
		ID:     id,
		Method: method,
		Params: params,
	})
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}

	if err := c.ws.writeText(reqBody); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			return fmt.Errorf("cdp %s error %d: %s", method, resp.Error.Code, resp.Error.Message)
		}
		if resultOut != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, resultOut)
		}
		return nil
	case <-c.done:
		return errors.New("cdp connection closed")
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

func (c *cdpClient) EvaluateString(ctx context.Context, expr string) (string, error) {
	var out struct {
		Result struct {
			Type  string `json:"type"`
			Value any    `json:"value"`
		} `json:"result"`
		ExceptionDetails any `json:"exceptionDetails"`
	}
	err := c.Call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
	}, &out)
	if err != nil {
		return "", err
	}
	if out.ExceptionDetails != nil || out.Result.Value == nil {
		return "", nil
	}
	switch v := out.Result.Value.(type) {
	case string:
		return v, nil
	case map[string]any:
		raw, err := json.Marshal(v)
		if err != nil {
			return "", nil
		}
		return string(raw), nil
	default:
		return "", nil
	}
}

func (c *cdpClient) Navigate(ctx context.Context, targetURL string) error {
	return c.Call(ctx, "Page.navigate", map[string]any{"url": targetURL}, nil)
}

func (c *cdpClient) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		for id, ch := range c.pending {
			delete(c.pending, id)
			close(ch)
		}
		c.mu.Unlock()
		err = c.ws.Close()
		close(c.done)
	})
	return err
}

// -----------------------------------------------------------------------------
// Firefox WebDriver BiDi client
// -----------------------------------------------------------------------------

type bidiMessage struct {
	Type    string          `json:"type"`
	ID      *int64          `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   string          `json:"error,omitempty"`
	Message string          `json:"message,omitempty"`
}

type bidiContextNode struct {
	Context  string            `json:"context"`
	URL      string            `json:"url"`
	Children []bidiContextNode `json:"children"`
}

type bidiContextInfo struct {
	Context string
	URL     string
}

type bidiClient struct {
	ws        *wsConn
	mu        sync.Mutex
	nextID    int64
	pending   map[int64]chan bidiMessage
	closed    bool
	done      chan struct{}
	closeOnce sync.Once
}

func dialBiDi(ctx context.Context, wsURL string) (*bidiClient, error) {
	ws, err := dialWS(ctx, wsURL)
	if err != nil {
		return nil, err
	}
	c := &bidiClient{
		ws:      ws,
		pending: make(map[int64]chan bidiMessage),
		done:    make(chan struct{}),
	}
	go c.readLoop()

	err = c.Call(ctx, "session.new", map[string]any{"capabilities": map[string]any{}}, nil)
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "session already exists") {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func (c *bidiClient) readLoop() {
	defer c.Close()
	for {
		raw, err := c.ws.readMessage()
		if err != nil {
			return
		}
		var msg bidiMessage
		if err := json.Unmarshal(raw, &msg); err != nil || msg.ID == nil {
			continue
		}
		c.mu.Lock()
		ch := c.pending[*msg.ID]
		if ch != nil {
			delete(c.pending, *msg.ID)
		}
		c.mu.Unlock()
		if ch != nil {
			ch <- msg
		}
	}
}

func (c *bidiClient) Call(ctx context.Context, method string, params any, resultOut any) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("bidi client closed")
	}
	c.nextID++
	id := c.nextID
	ch := make(chan bidiMessage, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	if params == nil {
		params = map[string]any{}
	}
	reqBody, err := json.Marshal(struct {
		ID     int64  `json:"id"`
		Method string `json:"method"`
		Params any    `json:"params"`
	}{
		ID:     id,
		Method: method,
		Params: params,
	})
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}

	if err := c.ws.writeText(reqBody); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}

	select {
	case resp := <-ch:
		if resp.Type == "error" || resp.Error != "" {
			return fmt.Errorf("bidi %s error (%s): %s", method, resp.Error, resp.Message)
		}
		if resultOut != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, resultOut)
		}
		return nil
	case <-c.done:
		return errors.New("bidi connection closed")
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

func flattenBiDiContexts(nodes []bidiContextNode, out []bidiContextInfo) []bidiContextInfo {
	for _, n := range nodes {
		if n.Context != "" {
			out = append(out, bidiContextInfo{Context: n.Context, URL: n.URL})
		}
		if len(n.Children) > 0 {
			out = flattenBiDiContexts(n.Children, out)
		}
	}
	return out
}

func selectBestBiDiContext(contexts []bidiContextInfo) string {
	var deepSeekSignIn string
	var deepSeekAny string
	var fallback string
	for _, c := range contexts {
		if c.Context == "" {
			continue
		}
		if isSignedInDeepSeekURL(c.URL) {
			return c.Context
		}
		if u, err := url.Parse(c.URL); err == nil && u.Scheme == "https" && strings.EqualFold(u.Host, "chat.deepseek.com") {
			if deepSeekSignIn == "" {
				deepSeekSignIn = c.Context
			}
			continue
		}
		if strings.Contains(strings.ToLower(c.URL), "deepseek.com") && deepSeekAny == "" {
			deepSeekAny = c.Context
		}
		if fallback == "" {
			fallback = c.Context
		}
	}
	switch {
	case deepSeekSignIn != "":
		return deepSeekSignIn
	case deepSeekAny != "":
		return deepSeekAny
	default:
		return fallback
	}
}

func (c *bidiClient) GetTree(ctx context.Context) ([]bidiContextInfo, error) {
	var out struct {
		Contexts []bidiContextNode `json:"contexts"`
	}
	if err := c.Call(ctx, "browsingContext.getTree", map[string]any{}, &out); err != nil {
		return nil, err
	}
	return flattenBiDiContexts(out.Contexts, nil), nil
}

func (c *bidiClient) EvaluateString(ctx context.Context, contextID, expr string) (string, error) {
	var out struct {
		Type   string `json:"type"`
		Result struct {
			Type  string `json:"type"`
			Value any    `json:"value"`
		} `json:"result"`
	}
	err := c.Call(ctx, "script.evaluate", map[string]any{
		"expression":   expr,
		"target":       map[string]any{"context": contextID},
		"awaitPromise": false,
	}, &out)
	if err != nil {
		return "", err
	}
	if out.Type != "success" || out.Result.Type != "string" {
		return "", nil
	}
	if s, ok := out.Result.Value.(string); ok {
		return s, nil
	}
	return "", nil
}

func (c *bidiClient) Navigate(ctx context.Context, contextID, targetURL string) error {
	return c.Call(ctx, "browsingContext.navigate", map[string]any{
		"context": contextID,
		"url":     targetURL,
		"wait":    "interactive",
	}, nil)
}

func (c *bidiClient) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		for id, ch := range c.pending {
			delete(c.pending, id)
			close(ch)
		}
		c.mu.Unlock()
		err = c.ws.Close()
		close(c.done)
	})
	return err
}

// -----------------------------------------------------------------------------
// browserAuthSession
// -----------------------------------------------------------------------------

// browserAuthSession runs a one-shot loopback HTTP server on 127.0.0.1:0 that
// serves only /complete?state=... once browser automation (Chromium CDP or
// Firefox WebDriver BiDi) confirms DeepSeek login on https://chat.deepseek.com
// and captures userToken. Upon capture, it generates a salted SHA-256 security
// code (DS-XXXX-XXXX-XXXX) and navigates the tab to /complete, shutting down
// the HTTP server immediately once flushed while keeping the browser tab open
// until Resolve() or Close()/esc.
type browserAuthSession struct {
	mu               sync.Mutex
	listener         net.Listener
	server           *http.Server
	localURL         string
	port             int
	state            string
	codeSalt         []byte
	codeHash         [32]byte
	securityCode     string
	token            string
	received         bool
	completeServed   bool
	consumed         bool
	httpClosed       bool
	closed           bool
	ssoMode          bool
	browserProc      *browserProc
	ctx              context.Context
	cancel           context.CancelFunc
	capturedCh       chan struct{}
	httpDoneCh       chan struct{}
	doneCh           chan struct{}
	timeoutTimer     *time.Timer
	captureOnce      sync.Once
	httpShutdownOnce sync.Once
	shutdownOnce     sync.Once
}

func startBrowserAuthSession(timeout time.Duration) (*browserAuthSession, error) {
	if timeout <= 0 {
		timeout = defaultBrowserAuthTimeout
	}

	state, err := generateAuthState()
	if err != nil {
		return nil, err
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		return nil, errors.New("unexpected non-TCP listener address")
	}

	ctx, cancel := context.WithCancel(context.Background())
	s := &browserAuthSession{
		listener:   ln,
		localURL:   fmt.Sprintf("http://127.0.0.1:%d", tcpAddr.Port),
		port:       tcpAddr.Port,
		state:      state,
		ctx:        ctx,
		cancel:     cancel,
		capturedCh: make(chan struct{}),
		httpDoneCh: make(chan struct{}),
		doneCh:     make(chan struct{}),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/complete", s.handleComplete)
	mux.HandleFunc("/callback", s.handleCallback)
	mux.HandleFunc("/", s.handleRoot)

	s.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	s.mu.Lock()
	s.timeoutTimer = time.AfterFunc(timeout, s.shutdownServer)
	s.mu.Unlock()

	go func() {
		_ = s.server.Serve(ln)
	}()

	return s, nil
}

// LaunchBrowser chooses between Firefox WebDriver BiDi and Chromium CDP using
// the OS default browser preference when available, falling back to whichever
// supported browser engine is installed. If neither is found or launch fails,
// it closes the session immediately and returns a clear error.
func (s *browserAuthSession) LaunchBrowser() error {
	pref := detectDefaultBrowser()
	chromeBin := findChromiumBrowser()
	ffBin := findFirefoxBrowser()

	type launchCandidate struct {
		engine string
		bin    string
	}
	var candidates []launchCandidate
	switch pref {
	case browserEngineFirefox:
		if ffBin != "" {
			candidates = append(candidates, launchCandidate{engine: browserEngineFirefox, bin: ffBin})
		}
		if chromeBin != "" {
			candidates = append(candidates, launchCandidate{engine: browserEngineChromium, bin: chromeBin})
		}
	default:
		if chromeBin != "" {
			candidates = append(candidates, launchCandidate{engine: browserEngineChromium, bin: chromeBin})
		}
		if ffBin != "" {
			candidates = append(candidates, launchCandidate{engine: browserEngineFirefox, bin: ffBin})
		}
	}

	if len(candidates) == 0 {
		s.Close()
		return errNoSupportedBrowser
	}

	var lastErr error
	for _, cand := range candidates {
		var proc *browserProc
		var err error
		if cand.engine == browserEngineFirefox {
			proc, err = launchFirefoxBrowser(s.ctx, cand.bin, deepSeekChatURL)
		} else {
			proc, err = launchChromiumBrowser(s.ctx, cand.bin, deepSeekChatURL)
		}
		if err != nil {
			lastErr = fmt.Errorf("could not launch %s for browser login: %w (press tab for Paste Token)", filepath.Base(cand.bin), err)
			continue
		}

		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = proc.Close()
			return errBrowserAuthExpired
		}
		s.browserProc = proc
		s.mu.Unlock()

		go s.watchBrowserProcess(proc)
		if cand.engine == browserEngineFirefox {
			go s.runBiDiPollLoop(proc)
		} else {
			go s.runCDPPollLoop(proc)
		}
		return nil
	}

	s.Close()
	if lastErr != nil {
		return lastErr
	}
	return errNoSupportedBrowser
}

// LaunchStandardBrowser enables the local Google / SSO helper page (/ and
// POST /callback) and opens it in the user's normal default browser with zero
// debugging flags so Google/Apple OAuth works without security warnings.
func (s *browserAuthSession) LaunchStandardBrowser() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errBrowserAuthExpired
	}
	s.ssoMode = true
	s.mu.Unlock()

	return openBrowser(s.localURL)
}

func (s *browserAuthSession) captureToken(rawToken string) (string, error) {
	token := normalizeToken(rawToken)
	if token == "" {
		return "", errors.New("empty userToken")
	}
	salt, err := generateCodeSalt()
	if err != nil {
		return "", err
	}
	code, err := generateHandoffCode()
	if err != nil {
		return "", err
	}
	hash := hashSecurityCode(salt, code)

	s.mu.Lock()
	if s.closed || s.received {
		s.mu.Unlock()
		return "", errBrowserAuthExpired
	}
	s.token = token
	s.codeSalt = salt
	s.codeHash = hash
	s.securityCode = code
	s.received = true
	completeURL := fmt.Sprintf("%s/complete?state=%s", s.localURL, url.QueryEscape(s.state))
	s.mu.Unlock()

	s.captureOnce.Do(func() {
		close(s.capturedCh)
	})
	return completeURL, nil
}

func (s *browserAuthSession) watchBrowserProcess(proc *browserProc) {
	if proc == nil || proc.waitCh == nil {
		return
	}
	select {
	case <-proc.waitCh:
		s.mu.Lock()
		hasTok := s.received && s.token != ""
		closed := s.closed
		s.mu.Unlock()
		if !hasTok && !closed {
			s.shutdownServer()
			return
		}
		_ = proc.Close()
	case <-s.doneCh:
	}
}

func (s *browserAuthSession) runCDPPollLoop(proc *browserProc) {
	var client *cdpClient
	var attachedWSURL string
	defer func() {
		if client != nil {
			_ = client.Close()
		}
	}()

	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-s.ctx.Done():
			return
		case <-proc.waitCh:
			return
		default:
		}

		desiredWSURL := proc.cdpWSURL
		if desiredWSURL == "" && proc.cdpHTTPBase != "" {
			fetchCtx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
			wsURL, fetchErr := fetchCDPPageWSURL(fetchCtx, proc.cdpHTTPBase)
			cancel()
			if fetchErr == nil && wsURL != "" {
				desiredWSURL = wsURL
			}
		}

		if desiredWSURL != "" && desiredWSURL != attachedWSURL {
			if client != nil {
				_ = client.Close()
				client = nil
				attachedWSURL = ""
			}
			dialCtx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
			c, err := dialCDP(dialCtx, desiredWSURL)
			cancel()
			if err == nil {
				client = c
				attachedWSURL = desiredWSURL
			}
		}

		if client != nil {
			evalCtx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
			rawVal, err := client.EvaluateString(evalCtx, cdpCaptureExpr)
			cancel()
			if err != nil {
				_ = client.Close()
				client = nil
				attachedWSURL = ""
			} else if normalizeToken(rawVal) != "" {
				completeURL, capErr := s.captureToken(rawVal)
				if capErr == nil && completeURL != "" {
					navCtx, navCancel := context.WithTimeout(s.ctx, 3*time.Second)
					_ = client.Navigate(navCtx, completeURL)
					navCancel()
				}
				return
			}
		}

		select {
		case <-s.ctx.Done():
			return
		case <-proc.waitCh:
			return
		case <-ticker.C:
		}
	}
}

func (s *browserAuthSession) runBiDiPollLoop(proc *browserProc) {
	var client *bidiClient
	defer func() {
		if client != nil {
			_ = client.Close()
		}
	}()

	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-s.ctx.Done():
			return
		case <-proc.waitCh:
			return
		default:
		}

		if client == nil && proc.bidiWSURL != "" {
			dialCtx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
			c, err := dialBiDi(dialCtx, proc.bidiWSURL)
			cancel()
			if err == nil {
				client = c
			}
		}

		if client != nil {
			treeCtx, treeCancel := context.WithTimeout(s.ctx, 2*time.Second)
			contexts, err := client.GetTree(treeCtx)
			treeCancel()
			if err != nil {
				_ = client.Close()
				client = nil
			} else if ctxID := selectBestBiDiContext(contexts); ctxID != "" {
				evalCtx, evalCancel := context.WithTimeout(s.ctx, 2*time.Second)
				rawVal, evalErr := client.EvaluateString(evalCtx, ctxID, cdpCaptureExpr)
				evalCancel()
				if evalErr != nil {
					select {
					case <-client.done:
						_ = client.Close()
						client = nil
					default:
					}
				} else if normalizeToken(rawVal) != "" {
					completeURL, capErr := s.captureToken(rawVal)
					if capErr == nil && completeURL != "" {
						navCtx, navCancel := context.WithTimeout(s.ctx, 3*time.Second)
						_ = client.Navigate(navCtx, ctxID, completeURL)
						navCancel()
					}
					return
				}
			}
		}

		select {
		case <-s.ctx.Done():
			return
		case <-proc.waitCh:
			return
		case <-ticker.C:
		}
	}
}

func (s *browserAuthSession) URL() string {
	return s.localURL
}

func (s *browserAuthSession) State() string {
	return s.state
}

func (s *browserAuthSession) SecurityCode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.securityCode
}

func (s *browserAuthSession) HandoffCode() string {
	return s.SecurityCode()
}

func (s *browserAuthSession) Captured() <-chan struct{} {
	return s.capturedCh
}

func (s *browserAuthSession) HTTPDone() <-chan struct{} {
	return s.httpDoneCh
}

func (s *browserAuthSession) Done() <-chan struct{} {
	return s.doneCh
}

func (s *browserAuthSession) HasToken() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.received && s.token != "" && !s.consumed
}

func (s *browserAuthSession) IsSSO() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ssoMode
}

func (s *browserAuthSession) IsClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// Resolve verifies input against the salted SHA-256 codeHash generated upon
// capture using subtle.ConstantTimeCompare. Once captured, only the matching
// security code unlocks the token (returning matched=true and shutting down the
// session and spawned browser). Before capture, non-code inputs return
// matched=false so callers may fall back to direct userToken entry.
func (s *browserAuthSession) Resolve(input string) (token string, matched bool, err error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return "", false, nil
	}

	s.mu.Lock()
	received := s.received
	consumed := s.consumed
	closed := s.closed
	tok := s.token
	salt := s.codeSalt
	codeHash := s.codeHash
	s.mu.Unlock()

	if consumed {
		return "", true, errBrowserAuthExpired
	}

	if !received || tok == "" {
		if looksLikeHandoffCode(trimmed) {
			if closed {
				return "", true, errBrowserAuthExpired
			}
			return "", true, errCallbackPending
		}
		if closed {
			return "", false, errBrowserAuthExpired
		}
		return "", false, nil
	}

	candidateHash := hashSecurityCode(salt, trimmed)
	if subtle.ConstantTimeCompare(candidateHash[:], codeHash[:]) == 1 {
		s.mu.Lock()
		if s.consumed || !s.received || s.token == "" {
			s.mu.Unlock()
			return "", true, errBrowserAuthExpired
		}
		resolved := s.token
		s.token = ""
		s.securityCode = ""
		s.consumed = true
		s.mu.Unlock()

		s.shutdownServer()
		return resolved, true, nil
	}

	return "", true, errInvalidHandoffCode
}

func (s *browserAuthSession) Close() {
	s.shutdownServer()
}

func (s *browserAuthSession) shutdownHTTPServer() {
	s.httpShutdownOnce.Do(func() {
		s.mu.Lock()
		s.httpClosed = true
		srv := s.server
		ln := s.listener
		s.mu.Unlock()

		if srv != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = srv.Shutdown(ctx)
			cancel()
		} else if ln != nil {
			_ = ln.Close()
		}
		close(s.httpDoneCh)
	})
}

func (s *browserAuthSession) shutdownServer() {
	s.shutdownOnce.Do(func() {
		s.cancel()

		s.mu.Lock()
		s.closed = true
		s.token = ""
		s.securityCode = ""
		if s.timeoutTimer != nil {
			s.timeoutTimer.Stop()
		}
		proc := s.browserProc
		s.browserProc = nil
		s.mu.Unlock()

		s.shutdownHTTPServer()
		if proc != nil {
			_ = proc.Close()
		}
		close(s.doneCh)
	})
}

func setBrowserAuthHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func prefersJSONAccept(accept string) bool {
	if accept == "" {
		return false
	}
	lower := strings.ToLower(accept)
	jsonIdx := strings.Index(lower, "application/json")
	if jsonIdx == -1 {
		return false
	}
	htmlIdx := strings.Index(lower, "text/html")
	return htmlIdx == -1 || jsonIdx < htmlIdx
}

func (s *browserAuthSession) bookmarkletURL() template.URL {
	js := fmt.Sprintf(
		"javascript:(()=>{try{var r=localStorage.getItem('userToken');if(!r){alert('No DeepSeek userToken found in localStorage. Please sign in to chat.deepseek.com first.');return;}var t=r;try{var p=JSON.parse(r);if(p&&typeof p==='object'&&p.value)t=p.value;else if(typeof p==='string')t=p;}catch(e){}t=String(t).trim().replace(/^Bearer\\s+/i,'');if(!t){alert('DeepSeek userToken is empty.');return;}var f=document.createElement('form');f.method='POST';f.action='http://127.0.0.1:%d/callback';var s=document.createElement('input');s.type='hidden';s.name='state';s.value='%s';f.appendChild(s);var k=document.createElement('input');k.type='hidden';k.name='token';k.value=t;f.appendChild(k);document.body.appendChild(f);f.submit();}catch(e){alert('Failed to read userToken: '+e);}})();",
		s.port,
		s.state,
	)
	return template.URL(js)
}

func (s *browserAuthSession) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		s.handleNotFound(w, r)
		return
	}

	s.mu.Lock()
	ssoMode := s.ssoMode
	closed := s.closed || s.httpClosed
	received := s.received
	s.mu.Unlock()

	if !ssoMode {
		s.handleNotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		setBrowserAuthHeaders(w)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	setBrowserAuthHeaders(w)
	if closed || received {
		w.WriteHeader(http.StatusGone)
		_ = browserErrorTmpl.Execute(w, struct {
			Title   string
			Message string
		}{
			Title:   "Login Session Closed",
			Message: "This login session has already completed or expired. Return to deepseek-tui to start a new one.",
		})
		return
	}

	_ = browserSSOIndexTmpl.Execute(w, struct {
		LocalURL       string
		Port           int
		State          string
		BookmarkletURL template.URL
		Snippet        string
	}{
		LocalURL:       s.localURL,
		Port:           s.port,
		State:          s.state,
		BookmarkletURL: s.bookmarkletURL(),
		Snippet:        "copy(localStorage.getItem('userToken'))",
	})
}

func (s *browserAuthSession) handleCallback(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	ssoMode := s.ssoMode
	s.mu.Unlock()
	if !ssoMode {
		s.handleNotFound(w, r)
		return
	}

	if r.Method != http.MethodPost {
		setBrowserAuthHeaders(w)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		setBrowserAuthHeaders(w)
		w.WriteHeader(http.StatusBadRequest)
		_ = browserErrorTmpl.Execute(w, struct {
			Title   string
			Message string
		}{
			Title:   "Invalid Request",
			Message: "Could not read submitted form data.",
		})
		return
	}

	state := r.FormValue("state")
	if len(state) != len(s.state) || subtle.ConstantTimeCompare([]byte(state), []byte(s.state)) != 1 {
		setBrowserAuthHeaders(w)
		w.WriteHeader(http.StatusBadRequest)
		_ = browserErrorTmpl.Execute(w, struct {
			Title   string
			Message string
		}{
			Title:   "Invalid Login State",
			Message: "State nonce mismatch. Please start from the local deepseek-tui login page and try again.",
		})
		return
	}

	token := normalizeToken(r.FormValue("token"))
	if token == "" {
		setBrowserAuthHeaders(w)
		w.WriteHeader(http.StatusBadRequest)
		_ = browserErrorTmpl.Execute(w, struct {
			Title   string
			Message string
		}{
			Title:   "Missing userToken",
			Message: "No valid DeepSeek userToken was received. Sign in at chat.deepseek.com and try again.",
		})
		return
	}

	if _, err := s.captureToken(token); err != nil {
		setBrowserAuthHeaders(w)
		w.WriteHeader(http.StatusGone)
		_ = browserErrorTmpl.Execute(w, struct {
			Title   string
			Message string
		}{
			Title:   "Session Already Completed",
			Message: "This login session has already completed or expired.",
		})
		return
	}

	redirectPath := "/complete?state=" + url.QueryEscape(s.state)
	wantsJSON := strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Requested-With")), "deepseek-tui-extension") ||
		prefersJSONAccept(r.Header.Get("Accept"))
	if wantsJSON {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(struct {
			Redirect string `json:"redirect"`
		}{
			Redirect: redirectPath,
		})
		return
	}

	setBrowserAuthHeaders(w)
	http.Redirect(w, r, redirectPath, http.StatusSeeOther)
}

func (s *browserAuthSession) handleNotFound(w http.ResponseWriter, r *http.Request) {
	setBrowserAuthHeaders(w)
	w.WriteHeader(http.StatusNotFound)
	_ = browserErrorTmpl.Execute(w, struct {
		Title   string
		Message string
	}{
		Title:   "DeepSeek Login In Progress",
		Message: "Sign in at chat.deepseek.com. This local endpoint activates only once login completes.",
	})
}

func (s *browserAuthSession) handleComplete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		setBrowserAuthHeaders(w)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	state := r.URL.Query().Get("state")
	if len(state) != len(s.state) || subtle.ConstantTimeCompare([]byte(state), []byte(s.state)) != 1 {
		setBrowserAuthHeaders(w)
		w.WriteHeader(http.StatusBadRequest)
		_ = browserErrorTmpl.Execute(w, struct {
			Title   string
			Message string
		}{
			Title:   "Invalid Login State",
			Message: "One-time state nonce mismatch.",
		})
		return
	}

	s.mu.Lock()
	switch {
	case s.closed || s.httpClosed || s.completeServed:
		s.mu.Unlock()
		setBrowserAuthHeaders(w)
		w.WriteHeader(http.StatusGone)
		_ = browserErrorTmpl.Execute(w, struct {
			Title   string
			Message string
		}{
			Title:   "Session Already Completed",
			Message: "This one-time security-code page has already been displayed or expired.",
		})
		return
	case !s.received || s.token == "" || s.securityCode == "":
		s.mu.Unlock()
		setBrowserAuthHeaders(w)
		w.WriteHeader(http.StatusConflict)
		_ = browserErrorTmpl.Execute(w, struct {
			Title   string
			Message string
		}{
			Title:   "Login Not Completed",
			Message: "No DeepSeek session has been confirmed yet.",
		})
		return
	}
	s.completeServed = true
	code := s.securityCode
	s.mu.Unlock()

	setBrowserAuthHeaders(w)
	w.Header().Set("Connection", "close")
	w.WriteHeader(http.StatusOK)
	_ = browserCallbackTmpl.Execute(w, struct {
		SecurityCode string
	}{
		SecurityCode: code,
	})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}

	// Shut down the local HTTP server immediately once flushed while keeping the
	// browser tab open until Resolve() or Close()/esc.
	go s.shutdownHTTPServer()
}

var browserSSOIndexTmpl = template.Must(template.New("sso_index").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="no-referrer">
<meta name="deepseek-tui-auth" content="{{.LocalURL}}" data-state="{{.State}}">
<title>Google / SSO Login · deepseek-tui</title>
<style>
  :root {
    color-scheme: dark light;
    --bg: #0b0e17;
    --glow: rgba(77, 107, 254, 0.22);
    --card: #141824;
    --surface: #0e121c;
    --border: rgba(125, 145, 194, 0.2);
    --fg: #edf1fc;
    --muted: #9aa5c2;
    --accent: #4d6bfe;
    --accent-hover: #3b58e8;
    --ok-bg: rgba(34, 197, 94, 0.14);
    --ok-fg: #6ee7b7;
    --ok-border: rgba(34, 197, 94, 0.35);
    --warn-bg: rgba(125, 145, 194, 0.1);
  }
  @media (prefers-color-scheme: light) {
    :root {
      --bg: #f3f6fc;
      --glow: rgba(77, 107, 254, 0.14);
      --card: #ffffff;
      --surface: #f7f9ff;
      --border: rgba(29, 78, 216, 0.16);
      --fg: #111827;
      --muted: #4b5563;
      --accent: #4d6bfe;
      --accent-hover: #3b58e8;
      --ok-bg: rgba(21, 128, 61, 0.1);
      --ok-fg: #15803d;
      --ok-border: rgba(21, 128, 61, 0.28);
      --warn-bg: rgba(29, 78, 216, 0.06);
    }
  }
  * { box-sizing: border-box; }
  body {
    margin: 0;
    min-height: 100vh;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 32px 16px;
    font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Inter, sans-serif;
    color: var(--fg);
    background:
      radial-gradient(640px 380px at 50% 10%, var(--glow), transparent 70%),
      var(--bg);
    line-height: 1.5;
  }
  .wrap { width: 100%; max-width: 640px; }
  .card {
    background: var(--card);
    border: 1px solid var(--border);
    border-radius: 16px;
    padding: 24px;
    margin-bottom: 14px;
    box-shadow: 0 18px 40px rgba(0, 0, 0, 0.22);
  }
  .topbar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    margin-bottom: 14px;
    flex-wrap: wrap;
  }
  .brand {
    display: inline-flex;
    align-items: center;
    gap: 10px;
    font-weight: 700;
    font-size: 1rem;
  }
  .pill {
    display: inline-flex;
    align-items: center;
    padding: 4px 10px;
    border-radius: 999px;
    font-size: 0.78rem;
    font-weight: 600;
    background: var(--warn-bg);
    color: var(--muted);
    border: 1px solid var(--border);
  }
  .pill.connected {
    background: var(--ok-bg);
    color: var(--ok-fg);
    border-color: var(--ok-border);
  }
  h1 { margin: 0 0 6px; font-size: 1.35rem; letter-spacing: -0.02em; }
  h2 { margin: 0 0 8px; font-size: 1.02rem; }
  p { margin: 0 0 12px; color: var(--muted); font-size: 0.93rem; }
  .btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    padding: 10px 16px;
    border-radius: 10px;
    border: 1px solid var(--accent);
    background: var(--accent);
    color: #fff;
    font-weight: 600;
    font-size: 0.93rem;
    text-decoration: none;
    cursor: pointer;
  }
  .btn:hover { background: var(--accent-hover); }
  .btn.secondary { background: transparent; color: var(--accent); }
  .btn.bookmarklet { background: var(--surface); border-color: var(--ok-border); color: var(--ok-fg); }
  code { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; }
  .snippet-row { display: flex; gap: 8px; align-items: center; margin-bottom: 12px; flex-wrap: wrap; }
  .snippet { flex: 1; min-width: 220px; background: var(--surface); border: 1px solid var(--border); border-radius: 8px; padding: 10px 12px; font-size: 0.86rem; overflow-x: auto; }
  form { display: flex; gap: 8px; flex-wrap: wrap; }
  input[type="password"] { flex: 1; min-width: 220px; padding: 10px 12px; border-radius: 10px; border: 1px solid var(--border); background: var(--surface); color: var(--fg); font-family: ui-monospace, monospace; }
</style>
</head>
<body>
<div class="wrap">
  <div class="card">
    <div class="topbar">
      <div class="brand">
        <svg width="26" height="26" viewBox="0 0 32 32" fill="none" aria-hidden="true">
          <rect width="32" height="32" rx="8" fill="#4D6BFE"/>
          <path d="M8.5 17.5C8.5 13 12 9.5 16.5 9.5C20.3 9.5 23.2 12 24 15.2C24.5 17.2 23.3 19.6 21.1 20.6C19.1 21.5 17.2 21.4 15.5 20.8C13.7 20.2 12.1 21 10.6 22C9.3 20.8 8.5 19.2 8.5 17.5Z" fill="#FFFFFF"/>
          <circle cx="19.2" cy="14.6" r="1.35" fill="#4D6BFE"/>
          <path d="M23.5 11.5L25 9.5L26 11.7L24 12.8" fill="#B6C6FF"/>
        </svg>
        <span>deepseek-tui</span>
      </div>
      <span class="pill" id="extStatus">Extension not detected</span>
    </div>
    <h1>Sign in via Standard Browser (Google / SSO)</h1>
    <p>Running on <code>{{.LocalURL}}</code> with zero debugging flags so Google/Apple SSO, 2FA, and CAPTCHAs work normally. Nothing leaves your machine.</p>
  </div>

  <div class="card">
    <h2>Step 1 · Open DeepSeek and sign in</h2>
    <p>Sign in with Google, Apple, email/password, 2FA, or CAPTCHA in a new tab. If the optional companion extension is installed, this page will redirect automatically as soon as sign-in completes.</p>
    <a class="btn" href="https://chat.deepseek.com" target="_blank" rel="noopener noreferrer">Open chat.deepseek.com ↗</a>
  </div>

  <div class="card">
    <h2>Step 2 · Fallback without the extension</h2>
    <p><strong>Option A (1-click bookmarklet):</strong> Drag this button to your bookmarks bar, then click it on your signed-in <code>chat.deepseek.com</code> tab:</p>
    <p><a class="btn bookmarklet" href="{{.BookmarkletURL}}">Send DeepSeek Token</a></p>
    <p><strong>Option B (DevTools console + paste):</strong> Run this in DevTools Console on <code>chat.deepseek.com</code> and paste the result below:</p>
    <div class="snippet-row">
      <code class="snippet" id="snippet">{{.Snippet}}</code>
      <button type="button" class="btn secondary" id="copyBtn" onclick="copySnippet()">Copy snippet</button>
    </div>
    <form method="POST" action="/callback">
      <input type="hidden" name="state" value="{{.State}}">
      <input type="password" name="token" placeholder="Paste userToken or JSON value…" autocomplete="off" required>
      <button type="submit" class="btn">Generate Security Code</button>
    </form>
  </div>
</div>
<script>
(function() {
  var port = {{.Port}};
  var state = "{{.State}}";
  var statusEl = document.getElementById('extStatus');
  var pollTimer = null;

  function triggerCapture() {
    window.postMessage({ type: 'DEEPSEEK_TUI_EXT_CHECK', port: port, state: state }, window.location.origin);
  }

  window.addEventListener('message', function(ev) {
    if (ev.source !== window || ev.origin !== window.location.origin || !ev.data) {
      return;
    }
    if (ev.data.type === 'DEEPSEEK_TUI_EXT_READY') {
      statusEl.textContent = 'Extension connected — waiting for DeepSeek sign-in...';
      statusEl.classList.add('connected');
      triggerCapture();
      if (!pollTimer) {
        pollTimer = setInterval(triggerCapture, 1000);
      }
    } else if (ev.data.type === 'DEEPSEEK_TUI_EXT_REDIRECT' && typeof ev.data.redirect === 'string' && ev.data.redirect.indexOf('/complete?') === 0) {
      if (pollTimer) {
        clearInterval(pollTimer);
        pollTimer = null;
      }
      window.location.href = ev.data.redirect;
    }
  });
})();

function copySnippet() {
  var text = document.getElementById('snippet').textContent;
  var btn = document.getElementById('copyBtn');
  if (navigator.clipboard && navigator.clipboard.writeText) {
    navigator.clipboard.writeText(text).then(function() {
      btn.textContent = 'Copied!';
      setTimeout(function() { btn.textContent = 'Copy snippet'; }, 1500);
    });
    return;
  }
  var ta = document.createElement('textarea');
  ta.value = text;
  document.body.appendChild(ta);
  ta.select();
  try { document.execCommand('copy'); btn.textContent = 'Copied!'; } catch (e) {}
  document.body.removeChild(ta);
}
</script>
</body>
</html>
`))

var browserCallbackTmpl = template.Must(template.New("complete").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="no-referrer">
<title>DeepSeek Login Complete · deepseek-tui</title>
<style>
  :root {
    color-scheme: dark light;
    --bg: #0b0e17;
    --glow: rgba(77, 107, 254, 0.22);
    --card: #141824;
    --surface: #0e121c;
    --border: rgba(125, 145, 194, 0.2);
    --fg: #edf1fc;
    --muted: #9aa5c2;
    --accent: #4d6bfe;
    --accent-hover: #3b58e8;
    --ok-bg: rgba(34, 197, 94, 0.14);
    --ok-fg: #6ee7b7;
    --ok-border: rgba(34, 197, 94, 0.35);
    --step-done: #4d6bfe;
  }
  @media (prefers-color-scheme: light) {
    :root {
      --bg: #f3f6fc;
      --glow: rgba(77, 107, 254, 0.14);
      --card: #ffffff;
      --surface: #f7f9ff;
      --border: rgba(29, 78, 216, 0.16);
      --fg: #111827;
      --muted: #4b5563;
      --accent: #4d6bfe;
      --accent-hover: #3b58e8;
      --ok-bg: rgba(21, 128, 61, 0.1);
      --ok-fg: #15803d;
      --ok-border: rgba(21, 128, 61, 0.28);
      --step-done: #4d6bfe;
    }
  }
  * { box-sizing: border-box; }
  body {
    margin: 0;
    min-height: 100vh;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 32px 16px;
    font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Inter, sans-serif;
    color: var(--fg);
    background:
      radial-gradient(640px 380px at 50% 15%, var(--glow), transparent 70%),
      var(--bg);
    line-height: 1.5;
  }
  .card {
    width: 100%;
    max-width: 560px;
    background: var(--card);
    border: 1px solid var(--border);
    border-radius: 18px;
    padding: 28px 28px 24px;
    box-shadow: 0 22px 48px rgba(0, 0, 0, 0.28);
  }
  .topbar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    margin-bottom: 20px;
  }
  .brand {
    display: inline-flex;
    align-items: center;
    gap: 10px;
    font-weight: 700;
    font-size: 1rem;
    letter-spacing: -0.01em;
  }
  .pill {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 4px 10px;
    border-radius: 999px;
    font-size: 0.78rem;
    font-weight: 600;
    background: var(--ok-bg);
    color: var(--ok-fg);
    border: 1px solid var(--ok-border);
  }
  h1 {
    margin: 0 0 6px;
    font-size: 1.45rem;
    letter-spacing: -0.02em;
  }
  .subtitle {
    margin: 0 0 20px;
    color: var(--muted);
    font-size: 0.95rem;
  }
  .steps {
    display: grid;
    grid-template-columns: repeat(3, 1fr);
    gap: 8px;
    margin-bottom: 20px;
  }
  .step {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: 10px;
    padding: 8px 10px;
    font-size: 0.78rem;
    font-weight: 600;
    color: var(--muted);
    text-align: center;
  }
  .step.done {
    color: var(--fg);
    border-color: rgba(77, 107, 254, 0.45);
  }
  .step.active {
    color: var(--fg);
    border-color: var(--step-done);
    box-shadow: 0 0 0 1px rgba(77, 107, 254, 0.3);
  }
  .code-card {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: 14px;
    padding: 18px 16px;
    text-align: center;
    margin-bottom: 18px;
  }
  .code-label {
    font-size: 0.75rem;
    text-transform: uppercase;
    letter-spacing: 0.08em;
    color: var(--muted);
    margin-bottom: 8px;
  }
  .code-box {
    font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
    font-size: clamp(1.25rem, 3.5vw, 1.65rem);
    font-weight: 700;
    letter-spacing: 0.09em;
    color: var(--fg);
    user-select: all;
    margin-bottom: 14px;
  }
  .btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 8px;
    width: 100%;
    padding: 12px 18px;
    border-radius: 10px;
    border: 0;
    background: var(--accent);
    color: #ffffff;
    font-size: 0.96rem;
    font-weight: 600;
    cursor: pointer;
    transition: background 0.15s ease;
  }
  .btn:hover { background: var(--accent-hover); }
  .btn.copied { background: #16a34a; }
  .privacy {
    margin: 0;
    font-size: 0.83rem;
    color: var(--muted);
    text-align: center;
  }
</style>
</head>
<body>
<div class="card">
  <div class="topbar">
    <div class="brand">
      <svg width="26" height="26" viewBox="0 0 32 32" fill="none" aria-hidden="true">
        <rect width="32" height="32" rx="8" fill="#4D6BFE"/>
        <path d="M8.5 17.5C8.5 13 12 9.5 16.5 9.5C20.3 9.5 23.2 12 24 15.2C24.5 17.2 23.3 19.6 21.1 20.6C19.1 21.5 17.2 21.4 15.5 20.8C13.7 20.2 12.1 21 10.6 22C9.3 20.8 8.5 19.2 8.5 17.5Z" fill="#FFFFFF"/>
        <circle cx="19.2" cy="14.6" r="1.35" fill="#4D6BFE"/>
        <path d="M23.5 11.5L25 9.5L26 11.7L24 12.8" fill="#B6C6FF"/>
      </svg>
      <span>deepseek-tui</span>
    </div>
    <span class="pill">
      <svg width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
        <path d="M13.3 4.3L6.6 11L2.7 7.1" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/>
      </svg>
      Verified locally
    </span>
  </div>

  <h1>DeepSeek Login Complete</h1>
  <p class="subtitle">Paste the one-time security code below into your terminal to finish signing in.</p>

  <div class="steps" aria-label="Login progress">
    <div class="step done">1. Signed in</div>
    <div class="step done">2. Code generated</div>
    <div class="step active">3. Paste in TUI</div>
  </div>

  <div class="code-card">
    <div class="code-label">One-Time Security Code</div>
    <div class="code-box" id="securityCode">{{.SecurityCode}}</div>
    <button type="button" class="btn" id="copyBtn" onclick="copyCode()">
      <svg width="16" height="16" viewBox="0 0 24 24" fill="none" aria-hidden="true">
        <rect x="9" y="9" width="11" height="11" rx="2" stroke="currentColor" stroke-width="2"/>
        <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" stroke="currentColor" stroke-width="2"/>
      </svg>
      <span id="copyLabel">Copy Security Code</span>
    </button>
  </div>

  <p class="privacy">Your session token stayed inside 127.0.0.1 memory and this local server is now shut down. You can close this tab after pasting.</p>
</div>
<script>
if (window.history && window.history.replaceState) {
  window.history.replaceState(null, '', window.location.pathname);
}
function setCopiedUI() {
  var btn = document.getElementById('copyBtn');
  var label = document.getElementById('copyLabel');
  btn.classList.add('copied');
  label.textContent = 'Copied!';
  setTimeout(function() {
    btn.classList.remove('copied');
    label.textContent = 'Copy Security Code';
  }, 1800);
}
function copyCode() {
  var code = document.getElementById('securityCode').textContent.trim();
  if (navigator.clipboard && navigator.clipboard.writeText) {
    navigator.clipboard.writeText(code).then(setCopiedUI, function() {
      fallbackCopy(code);
    });
    return;
  }
  fallbackCopy(code);
}
document.addEventListener('DOMContentLoaded', function() {
  var el = document.getElementById('securityCode');
  if (!el || !navigator.clipboard || !navigator.clipboard.writeText) {
    return;
  }
  navigator.clipboard.writeText(el.textContent.trim()).then(setCopiedUI).catch(function() {});
});
function fallbackCopy(code) {
  var ta = document.createElement('textarea');
  ta.value = code;
  ta.style.position = 'fixed';
  ta.style.opacity = '0';
  document.body.appendChild(ta);
  ta.select();
  try {
    document.execCommand('copy');
    setCopiedUI();
  } catch (e) {}
  document.body.removeChild(ta);
}
</script>
</body>
</html>
`))

var browserErrorTmpl = template.Must(template.New("error").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="no-referrer">
<title>deepseek-tui · Login Status</title>
<style>
  :root { color-scheme: dark light; --bg: #0b0e17; --card: #141824; --border: rgba(125,145,194,0.2); --fg: #edf1fc; --muted: #9aa5c2; --err: #f7768e; }
  @media (prefers-color-scheme: light) { :root { --bg: #f3f6fc; --card: #ffffff; --border: rgba(29,78,216,0.16); --fg: #111827; --muted: #4b5563; --err: #b91c1c; } }
  body { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Inter, sans-serif; background: var(--bg); color: var(--fg); margin: 0; padding: 48px 16px; line-height: 1.5; }
  .card { max-width: 520px; margin: 0 auto; background: var(--card); border: 1px solid var(--border); border-radius: 14px; padding: 28px; }
  h1 { margin: 0 0 8px; font-size: 1.25rem; color: var(--err); }
  p { margin: 0; color: var(--muted); }
</style>
</head>
<body>
<div class="card">
  <h1>{{.Title}}</h1>
  <p>{{.Message}}</p>
</div>
</body>
</html>
`))
