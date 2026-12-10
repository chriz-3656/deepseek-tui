package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNormalizeToken(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "empty", input: "", want: ""},
		{name: "whitespace", input: "   \t\n  ", want: ""},
		{name: "raw", input: "tok-raw-123", want: "tok-raw-123"},
		{name: "raw trimmed", input: "  tok-raw-123 \n", want: "tok-raw-123"},
		{name: "double quoted", input: `"tok-quoted-123"`, want: "tok-quoted-123"},
		{name: "single quoted", input: `'tok-quoted-123'`, want: "tok-quoted-123"},
		{name: "bearer prefix", input: "Bearer tok-bearer-123", want: "tok-bearer-123"},
		{name: "bearer lowercase extra space", input: "  bearer   tok-bearer-123  ", want: "tok-bearer-123"},
		{name: "quoted bearer", input: `"Bearer tok-quoted-bearer"`, want: "tok-quoted-bearer"},
		{
			name:  "deepseek localStorage json",
			input: `{"value":"eyJhbGciOiJIUzI1NiJ9.payload.sig","__version":0}`,
			want:  "eyJhbGciOiJIUzI1NiJ9.payload.sig",
		},
		{
			name:  "deepseek localStorage json with bearer",
			input: `  {"value":"Bearer jwt-from-json","__version":0}  `,
			want:  "jwt-from-json",
		},
		{
			name:  "double encoded localStorage json string",
			input: `"{\"value\":\"jwt-double-encoded\",\"__version\":0}"`,
			want:  "jwt-double-encoded",
		},
		{
			name:  "json empty value",
			input: `{"value":"","__version":0}`,
			want:  "",
		},
		{
			name:  "json whitespace value",
			input: `{"value":"   ","__version":0}`,
			want:  "",
		},
		{
			name:  "invalid json does not panic",
			input: `{"value":`,
			want:  `{"value":`,
		},
		{
			name:  "empty json object",
			input: `{}`,
			want:  `{}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeToken(tc.input); got != tc.want {
				t.Fatalf("normalizeToken(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestAuthMethodPathAndPersistence(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("DEEPSEEK_AUTH_METHOD", "")

	wantPath := filepath.Join(tmpHome, ".config", "deepseek.auth")
	if got := authMethodPath(); got != wantPath {
		t.Fatalf("authMethodPath() = %q, want %q", got, wantPath)
	}

	// Default when unset and no file exists.
	if got := loadAuthMethod(); got != authMethodPaste {
		t.Fatalf("default loadAuthMethod() = %q, want %q", got, authMethodPaste)
	}

	// Persist browser mode via saveAuthMethod / loadAuthMethod.
	if err := saveAuthMethod("BROWSER"); err != nil {
		t.Fatalf("saveAuthMethod: %v", err)
	}
	if got := loadAuthMethod(); got != authMethodBrowser {
		t.Fatalf("loaded method = %q, want %q", got, authMethodBrowser)
	}
	data, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("read auth method file: %v", err)
	}
	if string(data) != "browser\n" {
		t.Fatalf("file content = %q, want %q", data, "browser\n")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(wantPath)
		if err != nil {
			t.Fatalf("stat auth method file: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("file perm = %o, want 600", perm)
		}
	}

	// Persist paste mode via saveAuthMethodAt / loadAuthMethodAt.
	customPath := filepath.Join(t.TempDir(), "nested", "deepseek.auth")
	if err := saveAuthMethodAt(customPath, "  paste  "); err != nil {
		t.Fatalf("saveAuthMethodAt: %v", err)
	}
	if got := loadAuthMethodAt(customPath); got != authMethodPaste {
		t.Fatalf("loadAuthMethodAt = %q, want %q", got, authMethodPaste)
	}

	// Invalid method returns error and leaves existing file untouched.
	if err := saveAuthMethodAt(customPath, "oauth"); err == nil {
		t.Fatal("expected error for invalid auth method")
	}
	if got := loadAuthMethodAt(customPath); got != authMethodPaste {
		t.Fatalf("file modified after invalid save: got %q", got)
	}

	// Invalid file contents fall back to paste.
	badPath := filepath.Join(t.TempDir(), "bad.auth")
	if err := os.WriteFile(badPath, []byte("invalid-value\n"), 0o600); err != nil {
		t.Fatalf("seed bad file: %v", err)
	}
	if got := loadAuthMethodAt(badPath); got != authMethodPaste {
		t.Fatalf("invalid file fallback = %q, want %q", got, authMethodPaste)
	}

	// DEEPSEEK_AUTH_METHOD env override takes precedence over file.
	t.Setenv("DEEPSEEK_AUTH_METHOD", "browser")
	if got := loadAuthMethodAt(customPath); got != authMethodBrowser {
		t.Fatalf("env override = %q, want %q", got, authMethodBrowser)
	}
	t.Setenv("DEEPSEEK_AUTH_METHOD", "SSO")
	if got := loadAuthMethodAt(customPath); got != authMethodSSO {
		t.Fatalf("env override sso = %q, want %q", got, authMethodSSO)
	}
	t.Setenv("DEEPSEEK_AUTH_METHOD", "PASTE")
	if got := loadAuthMethod(); got != authMethodPaste {
		t.Fatalf("env override paste = %q, want %q", got, authMethodPaste)
	}
	// Persist sso mode via saveAuthMethod / loadAuthMethod.
	t.Setenv("DEEPSEEK_AUTH_METHOD", "")
	if err := saveAuthMethod("SSO"); err != nil {
		t.Fatalf("saveAuthMethod sso: %v", err)
	}
	if got := loadAuthMethod(); got != authMethodSSO {
		t.Fatalf("loaded sso method = %q, want %q", got, authMethodSSO)
	}
	// Invalid env value falls back to file.
	t.Setenv("DEEPSEEK_AUTH_METHOD", "unknown")
	if got := loadAuthMethod(); got != authMethodSSO {
		t.Fatalf("invalid env fallback = %q, want %q", got, authMethodSSO)
	}
}

func TestSecurityCodeSaltedSHA256AndFormat(t *testing.T) {
	salt1, err := generateCodeSalt()
	if err != nil {
		t.Fatalf("generateCodeSalt 1: %v", err)
	}
	salt2, err := generateCodeSalt()
	if err != nil {
		t.Fatalf("generateCodeSalt 2: %v", err)
	}
	if len(salt1) != 32 || len(salt2) != 32 {
		t.Fatalf("salt lens = %d, %d; want 32", len(salt1), len(salt2))
	}
	if bytes.Equal(salt1, salt2) {
		t.Fatal("two random salts should not match")
	}

	code, err := generateHandoffCode()
	if err != nil {
		t.Fatalf("generateHandoffCode: %v", err)
	}
	matchedFormat, err := regexp.MatchString(`^DS-[A-Z0-9]{4}-[A-Z0-9]{4}-[A-Z0-9]{4}$`, code)
	if err != nil || !matchedFormat {
		t.Fatalf("unexpected security code format: %q", code)
	}
	if !looksLikeHandoffCode(code) || !looksLikeHandoffCode("  "+strings.ToLower(code)+" ") {
		t.Fatalf("looksLikeHandoffCode rejected valid code %q", code)
	}
	if looksLikeHandoffCode("DS-123-4567-8901") || looksLikeHandoffCode("raw-token") {
		t.Fatal("looksLikeHandoffCode accepted invalid input")
	}

	h1 := hashSecurityCode(salt1, code)
	h2 := hashSecurityCode(salt1, "  "+strings.ToLower(code)+" \n")
	if h1 != h2 {
		t.Fatal("salted hash should canonicalize case and whitespace")
	}
	if h3 := hashSecurityCode(salt2, code); h1 == h3 {
		t.Fatal("different salts should produce different hashes")
	}
	if h4 := hashSecurityCode(salt1, "DS-0000-0000-0000"); code != "DS-0000-0000-0000" && h1 == h4 {
		t.Fatal("different codes should produce different hashes")
	}
}

func TestParseDevToolsAndLoopbackCheck(t *testing.T) {
	if port, ok := parseDevToolsActivePort("9222\n/devtools/browser/123\n"); !ok || port != 9222 {
		t.Fatalf("parseDevToolsActivePort valid = (%d, %v)", port, ok)
	}
	for _, bad := range []string{"", "not-a-port\n", "0\n", "70000\n"} {
		if port, ok := parseDevToolsActivePort(bad); ok {
			t.Fatalf("parseDevToolsActivePort(%q) = (%d, true), want false", bad, port)
		}
	}

	if port, ok := parseDevToolsStderrLine("DevTools listening on ws://127.0.0.1:45678/devtools/browser/abc"); !ok || port != 45678 {
		t.Fatalf("parseDevToolsStderrLine valid = (%d, %v)", port, ok)
	}
	if port, ok := parseDevToolsStderrLine("DevTools listening on ws://[::1]:45679/devtools/browser/abc"); !ok || port != 45679 {
		t.Fatalf("parseDevToolsStderrLine ipv6 loopback = (%d, %v)", port, ok)
	}
	for _, bad := range []string{
		"unrelated log line",
		"DevTools listening on ws://192.168.1.50:9222/devtools/browser/abc",
		"DevTools listening on http://127.0.0.1:9222/devtools/browser/abc",
		"DevTools listening on ws://127.0.0.1/devtools/browser/abc",
	} {
		if port, ok := parseDevToolsStderrLine(bad); ok {
			t.Fatalf("parseDevToolsStderrLine(%q) = (%d, true), want false", bad, port)
		}
	}

	if wsURL, ok := parseBiDiStderrLine("WebDriver BiDi listening on ws://127.0.0.1:41234"); !ok || wsURL != "ws://127.0.0.1:41234/session" {
		t.Fatalf("parseBiDiStderrLine bare = (%q, %v)", wsURL, ok)
	}
	if wsURL, ok := parseBiDiStderrLine("WebDriver BiDi listening on ws://127.0.0.1:41234/"); !ok || wsURL != "ws://127.0.0.1:41234/session" {
		t.Fatalf("parseBiDiStderrLine slash = (%q, %v)", wsURL, ok)
	}
	if wsURL, ok := parseBiDiStderrLine("WebDriver BiDi listening on ws://[::1]:41234/session"); !ok || wsURL != "ws://[::1]:41234/session" {
		t.Fatalf("parseBiDiStderrLine ipv6 = (%q, %v)", wsURL, ok)
	}
	for _, bad := range []string{
		"unrelated log line",
		"WebDriver BiDi listening on ws://192.168.1.50:41234",
		"WebDriver BiDi listening on http://127.0.0.1:41234",
	} {
		if wsURL, ok := parseBiDiStderrLine(bad); ok {
			t.Fatalf("parseBiDiStderrLine(%q) = (%q, true), want false", bad, wsURL)
		}
	}

	for _, host := range []string{"127.0.0.1:9222", "127.0.0.1", "[::1]:9222", "localhost:9222"} {
		if !isLoopbackHost(host) {
			t.Fatalf("isLoopbackHost(%q) = false, want true", host)
		}
	}
	for _, host := range []string{"", "example.com:9222", "10.0.0.1:9222", "192.168.1.1:9222"} {
		if isLoopbackHost(host) {
			t.Fatalf("isLoopbackHost(%q) = true, want false", host)
		}
	}
}

func TestFindChromiumAndFirefoxBrowserDiscovery(t *testing.T) {
	chromiumBins := []string{"chromium", "thorium-browser", "arc"}
	if runtime.GOOS == "windows" {
		chromiumBins = []string{"chrome.exe", "thorium.exe", "arc.exe"}
	}
	for _, binName := range chromiumBins {
		t.Run("chromium/"+binName, func(t *testing.T) {
			tmpBin := t.TempDir()
			fakeBin := filepath.Join(tmpBin, binName)
			if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatalf("write fake chromium: %v", err)
			}
			t.Setenv("PATH", tmpBin)
			if got := defaultFindChromiumBrowser(); got != fakeBin {
				t.Fatalf("defaultFindChromiumBrowser() = %q, want %q", got, fakeBin)
			}
		})
	}

	firefoxBins := []string{"firefox", "librewolf", "waterfox", "zen"}
	if runtime.GOOS == "windows" {
		firefoxBins = []string{"firefox.exe", "librewolf.exe", "waterfox.exe", "zen.exe"}
	}
	for _, binName := range firefoxBins {
		t.Run("firefox/"+binName, func(t *testing.T) {
			tmpBin := t.TempDir()
			fakeBin := filepath.Join(tmpBin, binName)
			if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatalf("write fake firefox: %v", err)
			}
			t.Setenv("PATH", tmpBin)
			if got := defaultFindFirefoxBrowser(); got != fakeBin {
				t.Fatalf("defaultFindFirefoxBrowser() = %q, want %q", got, fakeBin)
			}
		})
	}
}

func TestClassifyBrowserIdentifier(t *testing.T) {
	cases := []struct {
		id   string
		want string
	}{
		{"firefox.desktop", browserEngineFirefox},
		{"org.mozilla.firefox.desktop", browserEngineFirefox},
		{"io.gitlab.librewolf-community.desktop", browserEngineFirefox},
		{"net.waterfox.waterfox.desktop", browserEngineFirefox},
		{"zen-browser.desktop", browserEngineFirefox},
		{"FirefoxURL-308046B0AF4A39CB", browserEngineFirefox},
		{"google-chrome.desktop", browserEngineChromium},
		{"brave-browser.desktop", browserEngineChromium},
		{"microsoft-edge.desktop", browserEngineChromium},
		{"thorium-browser.desktop", browserEngineChromium},
		{"company.thebrowser.Browser", browserEngineChromium},
		{"ChromeHTML", browserEngineChromium},
		{"MSEdgeHTM", browserEngineChromium},
		{"com.apple.Safari", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := classifyBrowserIdentifier(tc.id); got != tc.want {
			t.Fatalf("classifyBrowserIdentifier(%q) = %q, want %q", tc.id, got, tc.want)
		}
	}
}

func assertBrowserAuthSecurityHeaders(t *testing.T, resp *http.Response) {
	t.Helper()
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := resp.Header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q, want no-referrer", got)
	}
}

func TestBrowserAuthSessionOnlyCompleteEndpoint(t *testing.T) {
	sess, err := startBrowserAuthSession(time.Minute)
	if err != nil {
		t.Fatalf("startBrowserAuthSession: %v", err)
	}
	defer sess.Close()

	parsedURL, err := url.Parse(sess.URL())
	if err != nil {
		t.Fatalf("parse session URL %q: %v", sess.URL(), err)
	}
	if parsedURL.Scheme != "http" || parsedURL.Hostname() != "127.0.0.1" || parsedURL.Port() == "" || parsedURL.Port() == "0" {
		t.Fatalf("unexpected local URL %q", sess.URL())
	}
	if len(sess.State()) != 32 {
		t.Fatalf("state len = %d, want 32", len(sess.State()))
	}
	// Security code must NOT be generated upfront before login confirmation.
	if sess.SecurityCode() != "" || sess.HandoffCode() != "" {
		t.Fatalf("expected empty security code before capture, got %q", sess.SecurityCode())
	}

	// GET / returns 404 without bookmarklet or DevTools instructions.
	resp, err := http.Get(sess.URL() + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	bodyBytes, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read / body: %v", err)
	}
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET / status = %d, want 404", resp.StatusCode)
	}
	assertBrowserAuthSecurityHeaders(t, resp)
	body := string(bodyBytes)
	for _, forbidden := range []string{"javascript:", "localStorage", "DevTools", "/callback"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("GET / must not contain %q", forbidden)
		}
	}

	// Unknown path and POST /callback (when not in SSO mode) return 404.
	notFoundResp, err := http.Get(sess.URL() + "/unknown")
	if err != nil {
		t.Fatalf("GET /unknown: %v", err)
	}
	notFoundResp.Body.Close()
	if notFoundResp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /unknown status = %d, want 404", notFoundResp.StatusCode)
	}

	cbNotFoundResp, err := http.PostForm(sess.URL()+"/callback", url.Values{
		"state": {sess.State()},
		"token": {"ignored"},
	})
	if err != nil {
		t.Fatalf("POST /callback in non-SSO mode: %v", err)
	}
	cbNotFoundResp.Body.Close()
	if cbNotFoundResp.StatusCode != http.StatusNotFound {
		t.Fatalf("POST /callback in non-SSO mode status = %d, want 404", cbNotFoundResp.StatusCode)
	}

	// Non-GET on /complete returns 405.
	postResp, err := http.Post(sess.URL()+"/complete?state="+url.QueryEscape(sess.State()), "text/plain", nil)
	if err != nil {
		t.Fatalf("POST /complete: %v", err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /complete status = %d, want 405", postResp.StatusCode)
	}

	// Wrong or missing state on /complete returns 400.
	badStateResp, err := http.Get(sess.URL() + "/complete?state=wrong")
	if err != nil {
		t.Fatalf("GET /complete wrong state: %v", err)
	}
	badStateResp.Body.Close()
	if badStateResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("GET /complete wrong state status = %d, want 400", badStateResp.StatusCode)
	}
	assertBrowserAuthSecurityHeaders(t, badStateResp)

	// Valid state before token capture returns 409 Conflict.
	beforeCapResp, err := http.Get(sess.URL() + "/complete?state=" + url.QueryEscape(sess.State()))
	if err != nil {
		t.Fatalf("GET /complete before capture: %v", err)
	}
	beforeCapResp.Body.Close()
	if beforeCapResp.StatusCode != http.StatusConflict {
		t.Fatalf("GET /complete before capture status = %d, want 409", beforeCapResp.StatusCode)
	}
	assertBrowserAuthSecurityHeaders(t, beforeCapResp)
}

func TestBrowserAuthSessionCaptureCompleteAndResolve(t *testing.T) {
	sess, err := startBrowserAuthSession(time.Minute)
	if err != nil {
		t.Fatalf("startBrowserAuthSession: %v", err)
	}
	defer sess.Close()

	// Before capture: code-shaped input returns errCallbackPending; non-code returns matched=false.
	if _, matched, err := sess.Resolve("DS-AAAA-BBBB-CCCC"); !matched || !errors.Is(err, errCallbackPending) {
		t.Fatalf("pre-capture code resolve: matched=%v err=%v", matched, err)
	}
	if _, matched, err := sess.Resolve("direct-token-fallback"); matched || err != nil {
		t.Fatalf("pre-capture fallback resolve: matched=%v err=%v", matched, err)
	}

	// Empty token capture fails without mutating session.
	if _, err := sess.captureToken(`{"value":"   "}`); err == nil {
		t.Fatal("expected error capturing empty token")
	}
	if sess.HasToken() || sess.SecurityCode() != "" {
		t.Fatal("failed capture mutated session state")
	}

	completeURL, err := sess.captureToken(`{"value":"Bearer captured-session-token","__version":0}`)
	if err != nil {
		t.Fatalf("captureToken: %v", err)
	}
	wantURL := sess.URL() + "/complete?state=" + url.QueryEscape(sess.State())
	if completeURL != wantURL {
		t.Fatalf("completeURL = %q, want %q", completeURL, wantURL)
	}

	select {
	case <-sess.Captured():
	case <-time.After(time.Second):
		t.Fatal("Captured() was not closed after captureToken")
	}

	code := sess.SecurityCode()
	if !looksLikeHandoffCode(code) {
		t.Fatalf("generated security code invalid: %q", code)
	}
	if !sess.HasToken() {
		t.Fatal("expected HasToken() == true after capture")
	}

	// Second capture attempt is rejected.
	if _, err := sess.captureToken("another-token"); !errors.Is(err, errBrowserAuthExpired) {
		t.Fatalf("second capture err = %v, want errBrowserAuthExpired", err)
	}

	// Fetch /complete page.
	resp, err := http.Get(completeURL)
	if err != nil {
		t.Fatalf("GET /complete: %v", err)
	}
	bodyBytes, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read /complete: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /complete status = %d, want 200", resp.StatusCode)
	}
	assertBrowserAuthSecurityHeaders(t, resp)

	body := string(bodyBytes)
	for _, want := range []string{
		"DeepSeek Login Complete",
		"Verified locally",
		"1. Signed in",
		"2. Code generated",
		"3. Paste in TUI",
		"#4D6BFE",
		code,
		"Copy Security Code",
		"label.textContent = 'Copied!'",
		"DOMContentLoaded",
		"navigator.clipboard.writeText(el.textContent.trim()).then(setCopiedUI).catch(function() {})",
		"127.0.0.1 memory and this local server is now shut down",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("/complete HTML missing %q", want)
		}
	}
	if strings.Contains(body, "captured-session-token") {
		t.Fatal("/complete HTML must never contain userToken")
	}

	// HTTP server shuts down immediately after serving /complete, while session stays open for Resolve().
	select {
	case <-sess.HTTPDone():
	case <-time.After(2 * time.Second):
		t.Fatal("HTTP server did not shut down after /complete")
	}
	if sess.IsClosed() {
		t.Fatal("session should remain open until security code is resolved")
	}
	if resp2, err := (&http.Client{Timeout: 500 * time.Millisecond}).Get(completeURL); err == nil {
		resp2.Body.Close()
		t.Fatalf("expected connection error after HTTP shutdown, got %d", resp2.StatusCode)
	}

	// Once captured, wrong code and non-code input are both rejected.
	wrongCode := "DS-0000-0000-0000"
	if wrongCode == code {
		wrongCode = "DS-9999-9999-9999"
	}
	if _, matched, err := sess.Resolve(wrongCode); !matched || !errors.Is(err, errInvalidHandoffCode) {
		t.Fatalf("wrong code resolve: matched=%v err=%v", matched, err)
	}
	if _, matched, err := sess.Resolve("raw-token-bypass"); !matched || !errors.Is(err, errInvalidHandoffCode) {
		t.Fatalf("non-code resolve after capture: matched=%v err=%v", matched, err)
	}

	// Matching code (case-insensitive & trimmed) unlocks token, clears secrets, and closes session.
	gotTok, matched, err := sess.Resolve("  " + strings.ToLower(code) + "  ")
	if !matched || err != nil || gotTok != "captured-session-token" {
		t.Fatalf("valid Resolve: tok=%q matched=%v err=%v", gotTok, matched, err)
	}
	if sess.HasToken() || sess.SecurityCode() != "" {
		t.Fatal("token/securityCode not cleared after Resolve")
	}
	select {
	case <-sess.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("Done() did not close after Resolve")
	}

	// One-time code cannot be reused.
	if _, matched, err := sess.Resolve(code); !matched || !errors.Is(err, errBrowserAuthExpired) {
		t.Fatalf("reused code resolve: matched=%v err=%v", matched, err)
	}
}

func TestBrowserAuthSessionCloseAndTimeout(t *testing.T) {
	sess, err := startBrowserAuthSession(time.Minute)
	if err != nil {
		t.Fatalf("startBrowserAuthSession: %v", err)
	}

	resp, err := http.Get(sess.URL() + "/")
	if err != nil {
		t.Fatalf("GET / before close: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET / status = %d, want 404", resp.StatusCode)
	}

	sess.Close()
	select {
	case <-sess.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("Close() did not signal Done()")
	}
	select {
	case <-sess.HTTPDone():
	case <-time.After(2 * time.Second):
		t.Fatal("Close() did not signal HTTPDone()")
	}
	if !sess.IsClosed() || sess.HasToken() {
		t.Fatalf("unexpected post-close state: closed=%v hasToken=%v", sess.IsClosed(), sess.HasToken())
	}
	if _, matched, err := sess.Resolve("DS-AAAA-BBBB-CCCC"); !matched || !errors.Is(err, errBrowserAuthExpired) {
		t.Fatalf("post-close resolve: matched=%v err=%v", matched, err)
	}
	if resp2, err := (&http.Client{Timeout: 500 * time.Millisecond}).Get(sess.URL() + "/"); err == nil {
		resp2.Body.Close()
		t.Fatalf("expected connection error after Close(), got status %d", resp2.StatusCode)
	}

	// Timeout also shuts down cleanly.
	timedOutSess, err := startBrowserAuthSession(30 * time.Millisecond)
	if err != nil {
		t.Fatalf("startBrowserAuthSession timeout: %v", err)
	}
	defer timedOutSess.Close()

	select {
	case <-timedOutSess.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("session did not auto-timeout")
	}
	if !timedOutSess.IsClosed() {
		t.Fatal("expected IsClosed() after timeout")
	}
}

// fakeCDPServer simulates Chromium's /json/list + RFC 6455 WebSocket CDP endpoint
// using only Go stdlib, supporting multiple tabs/polls before returning a token.
type fakeCDPServer struct {
	srv         *httptest.Server
	navigatedCh chan string
	mu          sync.Mutex
	evalCalls   int
	evalValues  []any
	targets     []cdpTarget
}

func startFakeCDPServer(t *testing.T, evalValues ...any) *fakeCDPServer {
	t.Helper()
	f := &fakeCDPServer{
		navigatedCh: make(chan string, 4),
		evalValues:  evalValues,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/json/list", func(w http.ResponseWriter, r *http.Request) {
		wsBase := "ws" + strings.TrimPrefix(f.srv.URL, "http")
		f.mu.Lock()
		targets := append([]cdpTarget(nil), f.targets...)
		f.mu.Unlock()
		if len(targets) == 0 {
			targets = []cdpTarget{
				{
					ID:                   "1",
					Type:                 "page",
					URL:                  deepSeekChatURL,
					WebSocketDebuggerURL: wsBase + "/devtools/page/1",
				},
			}
		} else {
			for i := range targets {
				if strings.HasPrefix(targets[i].WebSocketDebuggerURL, "/") {
					targets[i].WebSocketDebuggerURL = wsBase + targets[i].WebSocketDebuggerURL
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(targets)
	})
	mux.HandleFunc("/devtools/page/", f.handleWS)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeCDPServer) setTargets(targets []cdpTarget) {
	f.mu.Lock()
	f.targets = targets
	f.mu.Unlock()
}

func (f *fakeCDPServer) handleWS(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "bad websocket upgrade", http.StatusBadRequest)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	conn, brw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer conn.Close()

	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	if _, err := brw.WriteString(resp); err != nil {
		return
	}
	if err := brw.Flush(); err != nil {
		return
	}

	for {
		opcode, payload, err := readMaskedWSFrame(brw.Reader)
		if err != nil {
			return
		}
		if opcode == 0x8 {
			_ = writeServerWSFrame(conn, 0x8, nil)
			return
		}
		if opcode == 0x9 {
			_ = writeServerWSFrame(conn, 0xA, payload)
			continue
		}
		if opcode != 0x1 {
			continue
		}
		var req struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			continue
		}
		var reply any
		switch req.Method {
		case "Runtime.evaluate":
			f.mu.Lock()
			idx := f.evalCalls
			f.evalCalls++
			var val any
			if idx < len(f.evalValues) {
				val = f.evalValues[idx]
			} else if len(f.evalValues) > 0 {
				val = f.evalValues[len(f.evalValues)-1]
			}
			f.mu.Unlock()
			reply = map[string]any{
				"id": req.ID,
				"result": map[string]any{
					"result": map[string]any{
						"type":  "string",
						"value": val,
					},
				},
			}
		case "Page.navigate":
			var p struct {
				URL string `json:"url"`
			}
			_ = json.Unmarshal(req.Params, &p)
			select {
			case f.navigatedCh <- p.URL:
			default:
			}
			reply = map[string]any{
				"id":     req.ID,
				"result": map[string]any{"frameId": "main"},
			}
		default:
			reply = map[string]any{"id": req.ID, "result": map[string]any{}}
		}
		out, _ := json.Marshal(reply)
		if err := writeServerWSFrame(conn, 0x1, out); err != nil {
			return
		}
	}
}

func readMaskedWSFrame(br *bufio.Reader) (byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return 0, nil, err
	}
	opcode := hdr[0] & 0x0f
	masked := hdr[1]&0x80 != 0
	length := uint64(hdr[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(br, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	payload := make([]byte, int(length))
	if _, err := io.ReadFull(br, payload); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return opcode, payload, nil
}

func writeServerWSFrame(w io.Writer, opcode byte, payload []byte) error {
	var hdr [10]byte
	hdr[0] = 0x80 | (opcode & 0x0f)
	n := len(payload)
	idx := 2
	switch {
	case n <= 125:
		hdr[1] = byte(n)
	case n <= 65535:
		hdr[1] = 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		idx = 4
	default:
		hdr[1] = 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		idx = 10
	}
	frame := make([]byte, idx+n)
	copy(frame[:idx], hdr[:idx])
	copy(frame[idx:], payload)
	_, err := w.Write(frame)
	return err
}

func TestFetchCDPPageWSURLTargetPriority(t *testing.T) {
	cdp := startFakeCDPServer(t)
	cdp.setTargets([]cdpTarget{
		{ID: "bg", Type: "background_page", URL: "https://chat.deepseek.com", WebSocketDebuggerURL: "/devtools/page/bg"},
		{ID: "other", Type: "page", URL: "https://accounts.google.com/o/oauth2", WebSocketDebuggerURL: "/devtools/page/other"},
		{ID: "signin", Type: "page", URL: "https://chat.deepseek.com/sign_in", WebSocketDebuggerURL: "/devtools/page/signin"},
		{ID: "chat", Type: "page", URL: "https://chat.deepseek.com/", WebSocketDebuggerURL: "/devtools/page/chat"},
	})

	wsURL, err := fetchCDPPageWSURL(context.Background(), cdp.srv.URL)
	if err != nil {
		t.Fatalf("fetchCDPPageWSURL: %v", err)
	}
	if !strings.HasSuffix(wsURL, "/devtools/page/chat") {
		t.Fatalf("expected signed-in chat.deepseek.com target, got %q", wsURL)
	}

	// When only /sign_in and an OAuth tab exist, prefer /sign_in over unrelated tabs.
	cdp.setTargets([]cdpTarget{
		{ID: "other", Type: "page", URL: "https://accounts.google.com/o/oauth2", WebSocketDebuggerURL: "/devtools/page/other"},
		{ID: "signin", Type: "page", URL: "https://chat.deepseek.com/sign_in", WebSocketDebuggerURL: "/devtools/page/signin"},
	})
	wsURL, err = fetchCDPPageWSURL(context.Background(), cdp.srv.URL)
	if err != nil {
		t.Fatalf("fetchCDPPageWSURL sign_in fallback: %v", err)
	}
	if !strings.HasSuffix(wsURL, "/devtools/page/signin") {
		t.Fatalf("expected sign_in target, got %q", wsURL)
	}

	// Non-loopback CDP HTTP base is rejected.
	if _, err := fetchCDPPageWSURL(context.Background(), "http://192.168.1.5:9222"); err == nil {
		t.Fatal("expected error for non-loopback CDP base")
	}
}

func TestCDPAutoCaptureRedirectAndCodeVerification(t *testing.T) {
	cdp := startFakeCDPServer(t, "", `{"value":"Bearer cdp-captured-jwt","__version":0}`)
	// Start on an SSO / sign-in tab first, then switch to chat.deepseek.com.
	cdp.setTargets([]cdpTarget{
		{ID: "1", Type: "page", URL: "https://chat.deepseek.com/sign_in", WebSocketDebuggerURL: "/devtools/page/1"},
	})

	userDataDir, err := os.MkdirTemp("", "deepseek-test-profile-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(userDataDir) })

	origDetect := detectDefaultBrowser
	origFindChrome := findChromiumBrowser
	origFindFF := findFirefoxBrowser
	origLaunch := launchChromiumBrowser
	defer func() {
		detectDefaultBrowser = origDetect
		findChromiumBrowser = origFindChrome
		findFirefoxBrowser = origFindFF
		launchChromiumBrowser = origLaunch
	}()

	procWaitCh := make(chan struct{})
	var closeOnce sync.Once
	procClosed := make(chan struct{})

	detectDefaultBrowser = func() string { return browserEngineChromium }
	findChromiumBrowser = func() string { return "/fake/chromium" }
	findFirefoxBrowser = func() string { return "" }
	launchChromiumBrowser = func(ctx context.Context, bin, targetURL string) (*browserProc, error) {
		if bin != "/fake/chromium" || targetURL != deepSeekChatURL {
			t.Fatalf("unexpected launch args: bin=%q targetURL=%q", bin, targetURL)
		}
		return &chromiumProcess{
			cdpHTTPBase: cdp.srv.URL,
			userDataDir: userDataDir,
			waitCh:      procWaitCh,
			closeFn: func() error {
				closeOnce.Do(func() {
					close(procWaitCh)
					close(procClosed)
				})
				return nil
			},
		}, nil
	}

	sess, err := startBrowserAuthSession(time.Minute)
	if err != nil {
		t.Fatalf("startBrowserAuthSession: %v", err)
	}
	defer sess.Close()

	if err := sess.LaunchBrowser(); err != nil {
		t.Fatalf("LaunchBrowser: %v", err)
	}
	if sess.SecurityCode() != "" {
		t.Fatalf("security code must not exist before capture, got %q", sess.SecurityCode())
	}

	// Simulate user finishing SSO in a new chat.deepseek.com tab.
	go func() {
		time.Sleep(50 * time.Millisecond)
		cdp.setTargets([]cdpTarget{
			{ID: "1", Type: "page", URL: "https://chat.deepseek.com/sign_in", WebSocketDebuggerURL: "/devtools/page/1"},
			{ID: "2", Type: "page", URL: "https://chat.deepseek.com/", WebSocketDebuggerURL: "/devtools/page/2"},
		})
	}()

	// Wait for CDP capture confirmation and Page.navigate to /complete?state=<state>.
	select {
	case <-sess.Captured():
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Captured()")
	}

	var navURL string
	select {
	case navURL = <-cdp.navigatedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for CDP Page.navigate")
	}

	wantCompleteURL := sess.URL() + "/complete?state=" + url.QueryEscape(sess.State())
	if navURL != wantCompleteURL {
		t.Fatalf("navigated URL = %q, want %q", navURL, wantCompleteURL)
	}
	if strings.Contains(navURL, "cdp-captured-jwt") || strings.Contains(navURL, "token=") {
		t.Fatalf("redirect URL must never contain userToken: %q", navURL)
	}

	// Fetch /complete page as Chromium would after Page.navigate.
	resp, err := http.Get(navURL)
	if err != nil {
		t.Fatalf("GET /complete: %v", err)
	}
	bodyBytes, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read /complete: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /complete status = %d, want 200", resp.StatusCode)
	}
	assertBrowserAuthSecurityHeaders(t, resp)

	body := string(bodyBytes)
	for _, want := range []string{"DeepSeek Login Complete", sess.SecurityCode(), "Copy Security Code"} {
		if !strings.Contains(body, want) {
			t.Fatalf("/complete HTML missing %q", want)
		}
	}
	if strings.Contains(body, "cdp-captured-jwt") {
		t.Fatal("/complete HTML leaked userToken")
	}

	// HTTP server shuts down immediately after /complete, while browser stays open until Resolve().
	select {
	case <-sess.HTTPDone():
	case <-time.After(2 * time.Second):
		t.Fatal("HTTP server did not shut down after /complete")
	}
	if sess.IsClosed() {
		t.Fatal("session should remain open until security code is resolved")
	}
	if _, err := os.Stat(userDataDir); err != nil {
		t.Fatalf("userDataDir should still exist until Resolve/Close: %v", err)
	}

	// Once captured, non-code input cannot bypass security code verification.
	if _, matched, err := sess.Resolve("some-raw-token"); !matched || !errors.Is(err, errInvalidHandoffCode) {
		t.Fatalf("expected code-only rejection, got matched=%v err=%v", matched, err)
	}

	// Wrong security code is rejected.
	wrongCode := "DS-0000-0000-0000"
	if wrongCode == sess.SecurityCode() {
		wrongCode = "DS-9999-9999-9999"
	}
	if _, matched, err := sess.Resolve(wrongCode); !matched || !errors.Is(err, errInvalidHandoffCode) {
		t.Fatalf("wrong code: matched=%v err=%v", matched, err)
	}

	// Valid security code (case-insensitive & trimmed) resolves token, closes browser, and removes temp profile.
	gotTok, matched, err := sess.Resolve("  " + strings.ToLower(sess.SecurityCode()) + "  ")
	if !matched || err != nil || gotTok != "cdp-captured-jwt" {
		t.Fatalf("Resolve valid: tok=%q matched=%v err=%v", gotTok, matched, err)
	}

	select {
	case <-sess.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("session Done() did not close after Resolve")
	}
	select {
	case <-procClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("CDP browser process was not closed after Resolve")
	}
	if _, err := os.Stat(userDataDir); !os.IsNotExist(err) {
		t.Fatalf("userDataDir was not removed on Resolve: err=%v", err)
	}
}

// fakeBiDiServer simulates Firefox's WebDriver BiDi WebSocket endpoint over
// stdlib HTTP + RFC 6455 frames.
type fakeBiDiServer struct {
	srv         *httptest.Server
	navigatedCh chan string
	mu          sync.Mutex
	sessionNew  int
	evalCalls   int
	evalValues  []string
	contexts    []bidiContextNode
}

func startFakeBiDiServer(t *testing.T, evalValues ...string) *fakeBiDiServer {
	t.Helper()
	f := &fakeBiDiServer{
		navigatedCh: make(chan string, 4),
		evalValues:  evalValues,
		contexts: []bidiContextNode{
			{Context: "ctx-1", URL: deepSeekChatURL + "/"},
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/session", f.handleWS)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeBiDiServer) wsURL() string {
	return "ws" + strings.TrimPrefix(f.srv.URL, "http") + "/session"
}

func (f *fakeBiDiServer) setContexts(contexts []bidiContextNode) {
	f.mu.Lock()
	f.contexts = contexts
	f.mu.Unlock()
}

func (f *fakeBiDiServer) handleWS(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "bad websocket upgrade", http.StatusBadRequest)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	conn, brw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer conn.Close()

	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	if _, err := brw.WriteString(resp); err != nil {
		return
	}
	if err := brw.Flush(); err != nil {
		return
	}

	for {
		opcode, payload, err := readMaskedWSFrame(brw.Reader)
		if err != nil {
			return
		}
		if opcode == 0x8 {
			_ = writeServerWSFrame(conn, 0x8, nil)
			return
		}
		if opcode == 0x9 {
			_ = writeServerWSFrame(conn, 0xA, payload)
			continue
		}
		if opcode != 0x1 {
			continue
		}
		var req struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			continue
		}
		var reply any
		switch req.Method {
		case "session.new":
			f.mu.Lock()
			f.sessionNew++
			f.mu.Unlock()
			reply = map[string]any{
				"id":     req.ID,
				"type":   "success",
				"result": map[string]any{"sessionId": "fake-bidi-session"},
			}
		case "browsingContext.getTree":
			f.mu.Lock()
			contexts := append([]bidiContextNode(nil), f.contexts...)
			f.mu.Unlock()
			reply = map[string]any{
				"id":     req.ID,
				"type":   "success",
				"result": map[string]any{"contexts": contexts},
			}
		case "script.evaluate":
			var p struct {
				Target struct {
					Context string `json:"context"`
				} `json:"target"`
			}
			_ = json.Unmarshal(req.Params, &p)
			f.mu.Lock()
			idx := f.evalCalls
			f.evalCalls++
			var val string
			if idx < len(f.evalValues) {
				val = f.evalValues[idx]
			} else if len(f.evalValues) > 0 {
				val = f.evalValues[len(f.evalValues)-1]
			}
			f.mu.Unlock()
			reply = map[string]any{
				"id":   req.ID,
				"type": "success",
				"result": map[string]any{
					"type": "success",
					"result": map[string]any{
						"type":  "string",
						"value": val,
					},
				},
			}
		case "browsingContext.navigate":
			var p struct {
				Context string `json:"context"`
				URL     string `json:"url"`
			}
			_ = json.Unmarshal(req.Params, &p)
			select {
			case f.navigatedCh <- p.URL:
			default:
			}
			reply = map[string]any{
				"id":     req.ID,
				"type":   "success",
				"result": map[string]any{"navigation": "nav-1"},
			}
		default:
			reply = map[string]any{
				"id":      req.ID,
				"type":    "error",
				"error":   "unknown command",
				"message": req.Method,
			}
		}
		out, _ := json.Marshal(reply)
		if err := writeServerWSFrame(conn, 0x1, out); err != nil {
			return
		}
	}
}

func TestFirefoxBiDiAutoCaptureAndContextSelection(t *testing.T) {
	bidi := startFakeBiDiServer(t, "", `{"value":"Bearer bidi-captured-jwt","__version":0}`)
	bidi.setContexts([]bidiContextNode{
		{Context: "oauth-tab", URL: "https://accounts.google.com/signin"},
		{
			Context: "signin-tab",
			URL:     "https://chat.deepseek.com/sign_in",
			Children: []bidiContextNode{
				{Context: "nested-chat", URL: "https://chat.deepseek.com/"},
			},
		},
	})

	userDataDir, err := os.MkdirTemp("", "deepseek-test-ff-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(userDataDir) })

	origDetect := detectDefaultBrowser
	origFindChrome := findChromiumBrowser
	origFindFF := findFirefoxBrowser
	origLaunchChrome := launchChromiumBrowser
	origLaunchFF := launchFirefoxBrowser
	defer func() {
		detectDefaultBrowser = origDetect
		findChromiumBrowser = origFindChrome
		findFirefoxBrowser = origFindFF
		launchChromiumBrowser = origLaunchChrome
		launchFirefoxBrowser = origLaunchFF
	}()

	procWaitCh := make(chan struct{})
	var closeOnce sync.Once
	procClosed := make(chan struct{})

	// OS default is Firefox while both browsers are installed -> Firefox BiDi must be preferred.
	detectDefaultBrowser = func() string { return browserEngineFirefox }
	findChromiumBrowser = func() string { return "/fake/chromium" }
	findFirefoxBrowser = func() string { return "/fake/firefox" }
	launchChromiumBrowser = func(ctx context.Context, bin, targetURL string) (*browserProc, error) {
		t.Fatal("Chromium launcher must not be called first when OS default browser is Firefox")
		return nil, nil
	}
	launchFirefoxBrowser = func(ctx context.Context, bin, targetURL string) (*browserProc, error) {
		if bin != "/fake/firefox" || targetURL != deepSeekChatURL {
			t.Fatalf("unexpected firefox launch args: bin=%q targetURL=%q", bin, targetURL)
		}
		return &browserProc{
			bidiWSURL:   bidi.wsURL(),
			userDataDir: userDataDir,
			waitCh:      procWaitCh,
			closeFn: func() error {
				closeOnce.Do(func() {
					close(procWaitCh)
					close(procClosed)
				})
				return nil
			},
		}, nil
	}

	sess, err := startBrowserAuthSession(time.Minute)
	if err != nil {
		t.Fatalf("startBrowserAuthSession: %v", err)
	}
	defer sess.Close()

	if err := sess.LaunchBrowser(); err != nil {
		t.Fatalf("LaunchBrowser: %v", err)
	}

	select {
	case <-sess.Captured():
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for BiDi Captured()")
	}

	var navURL string
	select {
	case navURL = <-bidi.navigatedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for BiDi browsingContext.navigate")
	}

	wantCompleteURL := sess.URL() + "/complete?state=" + url.QueryEscape(sess.State())
	if navURL != wantCompleteURL {
		t.Fatalf("BiDi navigated URL = %q, want %q", navURL, wantCompleteURL)
	}

	resp, err := http.Get(navURL)
	if err != nil {
		t.Fatalf("GET /complete: %v", err)
	}
	bodyBytes, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read /complete: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /complete status = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(string(bodyBytes), sess.SecurityCode()) {
		t.Fatalf("/complete HTML missing security code %q", sess.SecurityCode())
	}

	select {
	case <-sess.HTTPDone():
	case <-time.After(2 * time.Second):
		t.Fatal("HTTP server did not shut down after /complete")
	}

	gotTok, matched, err := sess.Resolve(sess.SecurityCode())
	if !matched || err != nil || gotTok != "bidi-captured-jwt" {
		t.Fatalf("BiDi Resolve: tok=%q matched=%v err=%v", gotTok, matched, err)
	}
	select {
	case <-procClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("Firefox process was not closed on Resolve")
	}
	if _, err := os.Stat(userDataDir); !os.IsNotExist(err) {
		t.Fatalf("Firefox userDataDir not removed on Resolve: err=%v", err)
	}
}

func TestLaunchBrowserPreferenceAndFallback(t *testing.T) {
	origDetect := detectDefaultBrowser
	origFindChrome := findChromiumBrowser
	origFindFF := findFirefoxBrowser
	origLaunchChrome := launchChromiumBrowser
	origLaunchFF := launchFirefoxBrowser
	defer func() {
		detectDefaultBrowser = origDetect
		findChromiumBrowser = origFindChrome
		findFirefoxBrowser = origFindFF
		launchChromiumBrowser = origLaunchChrome
		launchFirefoxBrowser = origLaunchFF
	}()

	// Default Firefox fails to launch -> automatically falls back to Chromium.
	cdp := startFakeCDPServer(t, "")
	userDataDir, err := os.MkdirTemp("", "deepseek-fallback-chrome-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(userDataDir) })

	detectDefaultBrowser = func() string { return browserEngineFirefox }
	findFirefoxBrowser = func() string { return "/fake/firefox" }
	findChromiumBrowser = func() string { return "/fake/chromium" }
	launchFirefoxBrowser = func(ctx context.Context, bin, targetURL string) (*browserProc, error) {
		return nil, errors.New("firefox launch failed")
	}
	var launchedChrome bool
	launchChromiumBrowser = func(ctx context.Context, bin, targetURL string) (*browserProc, error) {
		launchedChrome = true
		waitCh := make(chan struct{})
		var once sync.Once
		return &browserProc{
			cdpHTTPBase: cdp.srv.URL,
			userDataDir: userDataDir,
			waitCh:      waitCh,
			closeFn: func() error {
				once.Do(func() { close(waitCh) })
				return nil
			},
		}, nil
	}

	sess, err := startBrowserAuthSession(time.Minute)
	if err != nil {
		t.Fatalf("startBrowserAuthSession: %v", err)
	}
	if err := sess.LaunchBrowser(); err != nil {
		t.Fatalf("LaunchBrowser fallback to Chromium failed: %v", err)
	}
	if !launchedChrome {
		t.Fatal("expected fallback to launchChromiumBrowser when Firefox failed")
	}
	sess.Close()

	// Default Chromium, but only Firefox installed -> launches Firefox.
	bidi := startFakeBiDiServer(t, "")
	ffDir, err := os.MkdirTemp("", "deepseek-only-ff-*")
	if err != nil {
		t.Fatalf("MkdirTemp ff: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(ffDir) })

	detectDefaultBrowser = func() string { return browserEngineChromium }
	findChromiumBrowser = func() string { return "" }
	findFirefoxBrowser = func() string { return "/fake/firefox" }
	var launchedFF bool
	launchFirefoxBrowser = func(ctx context.Context, bin, targetURL string) (*browserProc, error) {
		launchedFF = true
		waitCh := make(chan struct{})
		var once sync.Once
		return &browserProc{
			bidiWSURL:   bidi.wsURL(),
			userDataDir: ffDir,
			waitCh:      waitCh,
			closeFn: func() error {
				once.Do(func() { close(waitCh) })
				return nil
			},
		}, nil
	}

	sess2, err := startBrowserAuthSession(time.Minute)
	if err != nil {
		t.Fatalf("startBrowserAuthSession 2: %v", err)
	}
	if err := sess2.LaunchBrowser(); err != nil {
		t.Fatalf("LaunchBrowser fallback to Firefox failed: %v", err)
	}
	if !launchedFF {
		t.Fatal("expected launchFirefoxBrowser when only Firefox is installed")
	}
	sess2.Close()
}

func TestCDPProcessExitBeforeCaptureAndErrors(t *testing.T) {
	origDetect := detectDefaultBrowser
	origFindChrome := findChromiumBrowser
	origFindFF := findFirefoxBrowser
	origLaunch := launchChromiumBrowser
	defer func() {
		detectDefaultBrowser = origDetect
		findChromiumBrowser = origFindChrome
		findFirefoxBrowser = origFindFF
		launchChromiumBrowser = origLaunch
	}()

	detectDefaultBrowser = func() string { return browserEngineChromium }
	findFirefoxBrowser = func() string { return "" }

	// Case 1: Chromium closes before capturing a token -> session shuts down and cleans temp dir.
	userDataDir, err := os.MkdirTemp("", "deepseek-test-exit-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(userDataDir) })

	procWaitCh := make(chan struct{})
	findChromiumBrowser = func() string { return "/fake/chromium" }
	launchChromiumBrowser = func(ctx context.Context, bin, targetURL string) (*browserProc, error) {
		return &browserProc{
			userDataDir: userDataDir,
			waitCh:      procWaitCh,
		}, nil
	}

	sess, err := startBrowserAuthSession(time.Minute)
	if err != nil {
		t.Fatalf("startBrowserAuthSession: %v", err)
	}
	defer sess.Close()

	if err := sess.LaunchBrowser(); err != nil {
		t.Fatalf("LaunchBrowser: %v", err)
	}

	close(procWaitCh)
	select {
	case <-sess.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("session did not shut down when CDP browser exited early")
	}
	if _, err := os.Stat(userDataDir); !os.IsNotExist(err) {
		t.Fatalf("userDataDir not cleaned on early exit: err=%v", err)
	}

	// Case 2: No supported browser found -> closes session and returns errNoSupportedBrowser.
	findChromiumBrowser = func() string { return "" }
	sess2, err := startBrowserAuthSession(time.Minute)
	if err != nil {
		t.Fatalf("startBrowserAuthSession 2: %v", err)
	}
	defer sess2.Close()

	if err := sess2.LaunchBrowser(); !errors.Is(err, errNoSupportedBrowser) {
		t.Fatalf("LaunchBrowser with no browser = %v, want errNoSupportedBrowser", err)
	}
	select {
	case <-sess2.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("session 2 did not close when no supported browser found")
	}

	// Case 3: Launch failure closes session and returns a clear error.
	findChromiumBrowser = func() string { return "/fake/chromium" }
	launchChromiumBrowser = func(ctx context.Context, bin, targetURL string) (*browserProc, error) {
		return nil, errors.New("cdp launch failed")
	}
	sess3, err := startBrowserAuthSession(time.Minute)
	if err != nil {
		t.Fatalf("startBrowserAuthSession 3: %v", err)
	}
	defer sess3.Close()

	err = sess3.LaunchBrowser()
	if err == nil || !strings.Contains(err.Error(), "could not launch chromium") || !strings.Contains(err.Error(), "cdp launch failed") {
		t.Fatalf("unexpected launch error: %v", err)
	}
	select {
	case <-sess3.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("session 3 did not close on launch error")
	}
}

func TestParseStealthArgsLogin(t *testing.T) {
	for _, flag := range []string{"--login", "-login"} {
		opts, err := parseStealthArgs([]string{flag})
		if err != nil {
			t.Fatalf("parseStealthArgs(%q): %v", flag, err)
		}
		if !opts.login {
			t.Fatalf("parseStealthArgs(%q) login = false, want true", flag)
		}
	}
}

func TestRunLoginModeCDPAutoCapture(t *testing.T) {
	cdp := startFakeCDPServer(t, `{"value":"cli-cdp-token","__version":0}`)
	userDataDir, err := os.MkdirTemp("", "deepseek-cli-cdp-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(userDataDir) })

	origDetect := detectDefaultBrowser
	origFindChrome := findChromiumBrowser
	origFindFF := findFirefoxBrowser
	origLaunch := launchChromiumBrowser
	defer func() {
		detectDefaultBrowser = origDetect
		findChromiumBrowser = origFindChrome
		findFirefoxBrowser = origFindFF
		launchChromiumBrowser = origLaunch
	}()

	procWaitCh := make(chan struct{})
	var closeOnce sync.Once
	detectDefaultBrowser = func() string { return browserEngineChromium }
	findChromiumBrowser = func() string { return "/fake/chromium" }
	findFirefoxBrowser = func() string { return "" }
	launchChromiumBrowser = func(ctx context.Context, bin, targetURL string) (*browserProc, error) {
		return &chromiumProcess{
			cdpHTTPBase: cdp.srv.URL,
			userDataDir: userDataDir,
			waitCh:      procWaitCh,
			closeFn: func() error {
				closeOnce.Do(func() { close(procWaitCh) })
				return nil
			},
		}, nil
	}

	tokenFile := filepath.Join(t.TempDir(), "deepseek.token")
	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()

	var outBuf, errBuf bytes.Buffer
	exitCh := make(chan int, 1)
	go func() {
		exitCh <- runLoginMode(pr, &outBuf, &errBuf, tokenFile)
	}()

	var navURL string
	select {
	case navURL = <-cdp.navigatedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for CDP Page.navigate in runLoginMode")
	}

	resp, err := http.Get(navURL)
	if err != nil {
		t.Fatalf("GET /complete: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read /complete: %v", err)
	}
	codeMatch := regexp.MustCompile(`DS-[A-Z0-9]{4}-[A-Z0-9]{4}-[A-Z0-9]{4}`).FindSubmatch(body)
	if len(codeMatch) != 1 {
		t.Fatalf("could not extract security code from /complete HTML: %q", body)
	}

	if _, err := io.WriteString(pw, strings.ToLower(string(codeMatch[0]))+"\n"); err != nil {
		t.Fatalf("write security code: %v", err)
	}

	select {
	case code := <-exitCh:
		if code != 0 {
			t.Fatalf("runLoginMode CDP exit = %d, stderr = %q", code, errBuf.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runLoginMode CDP did not finish")
	}

	stdout := outBuf.String()
	for _, forbidden := range []string{"localStorage", "DevTools", "bookmarklet"} {
		if strings.Contains(stdout, forbidden) {
			t.Fatalf("CLI login output should not mention %q: %q", forbidden, stdout)
		}
	}
	saved, err := os.ReadFile(tokenFile)
	if err != nil {
		t.Fatalf("read saved token: %v", err)
	}
	if strings.TrimSpace(string(saved)) != "cli-cdp-token" {
		t.Fatalf("saved token = %q, want cli-cdp-token", saved)
	}
	if _, err := os.Stat(userDataDir); !os.IsNotExist(err) {
		t.Fatalf("userDataDir not removed after runLoginMode: err=%v", err)
	}
}

func TestRunLoginModeDirectFallbackAndErrors(t *testing.T) {
	origDetect := detectDefaultBrowser
	origFindChrome := findChromiumBrowser
	origFindFF := findFirefoxBrowser
	origLaunch := launchChromiumBrowser
	defer func() {
		detectDefaultBrowser = origDetect
		findChromiumBrowser = origFindChrome
		findFirefoxBrowser = origFindFF
		launchChromiumBrowser = origLaunch
	}()

	// Missing supported browser returns exit 1 with descriptive error.
	detectDefaultBrowser = func() string { return "" }
	findChromiumBrowser = func() string { return "" }
	findFirefoxBrowser = func() string { return "" }
	var outBuf, errBuf bytes.Buffer
	code := runLoginMode(strings.NewReader(""), &outBuf, &errBuf, filepath.Join(t.TempDir(), "unused.token"))
	if code != 1 {
		t.Fatalf("no-browser exit = %d, want 1", code)
	}
	if !strings.Contains(errBuf.String(), errNoSupportedBrowser.Error()) {
		t.Fatalf("expected errNoSupportedBrowser in stderr, got %q", errBuf.String())
	}

	// Direct token input on stdin before CDP capture works as fallback and cleans up temp dir.
	cdp := startFakeCDPServer(t, "")
	userDataDir, err := os.MkdirTemp("", "deepseek-cli-fallback-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(userDataDir) })

	waitCh := make(chan struct{})
	var closeOnce sync.Once
	detectDefaultBrowser = func() string { return browserEngineChromium }
	findChromiumBrowser = func() string { return "/fake/chromium" }
	launchChromiumBrowser = func(ctx context.Context, bin, targetURL string) (*browserProc, error) {
		return &chromiumProcess{
			cdpHTTPBase: cdp.srv.URL,
			userDataDir: userDataDir,
			waitCh:      waitCh,
			closeFn: func() error {
				closeOnce.Do(func() { close(waitCh) })
				return nil
			},
		}, nil
	}

	tokenFile := filepath.Join(t.TempDir(), "deepseek.token")
	outBuf.Reset()
	errBuf.Reset()
	code = runLoginMode(strings.NewReader(`{"value":"direct-cli-tok"}`+"\n"), &outBuf, &errBuf, tokenFile)
	if code != 0 {
		t.Fatalf("direct fallback exit = %d, stderr = %q", code, errBuf.String())
	}
	saved, err := os.ReadFile(tokenFile)
	if err != nil {
		t.Fatalf("read token file: %v", err)
	}
	if strings.TrimSpace(string(saved)) != "direct-cli-tok" {
		t.Fatalf("saved token = %q, want %q", saved, "direct-cli-tok")
	}
	if _, err := os.Stat(userDataDir); !os.IsNotExist(err) {
		t.Fatalf("userDataDir not cleaned after direct fallback: err=%v", err)
	}

	// Empty EOF aborts cleanly without hanging.
	userDataDir2, err := os.MkdirTemp("", "deepseek-cli-eof-*")
	if err != nil {
		t.Fatalf("MkdirTemp 2: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(userDataDir2) })
	waitCh2 := make(chan struct{})
	var closeOnce2 sync.Once
	launchChromiumBrowser = func(ctx context.Context, bin, targetURL string) (*chromiumProcess, error) {
		return &chromiumProcess{
			cdpHTTPBase: cdp.srv.URL,
			userDataDir: userDataDir2,
			waitCh:      waitCh2,
			closeFn: func() error {
				closeOnce2.Do(func() { close(waitCh2) })
				return nil
			},
		}, nil
	}
	outBuf.Reset()
	errBuf.Reset()
	code = runLoginMode(strings.NewReader(""), &outBuf, &errBuf, filepath.Join(t.TempDir(), "unused.token"))
	if code != 1 {
		t.Fatalf("EOF exit = %d, want 1", code)
	}
}

func TestBrowserAuthSessionSSOModeExtensionJSONAnd303(t *testing.T) {
	origOpen := openBrowser
	var opened []string
	openBrowser = func(rawURL string) error {
		opened = append(opened, rawURL)
		return nil
	}
	defer func() { openBrowser = origOpen }()

	// Case 1: Extension JSON callback flow.
	sess, err := startBrowserAuthSession(time.Minute)
	if err != nil {
		t.Fatalf("startBrowserAuthSession: %v", err)
	}
	defer sess.Close()

	if err := sess.LaunchStandardBrowser(); err != nil {
		t.Fatalf("LaunchStandardBrowser: %v", err)
	}
	if !sess.IsSSO() {
		t.Fatal("expected IsSSO() == true after LaunchStandardBrowser")
	}
	if len(opened) != 1 || opened[0] != sess.URL() {
		t.Fatalf("opened URLs = %v, want [%s]", opened, sess.URL())
	}

	// GET / serves the Google / SSO page with extension meta, bridge events, bookmarklet, and form.
	indexResp, err := http.Get(sess.URL() + "/")
	if err != nil {
		t.Fatalf("GET / in SSO mode: %v", err)
	}
	indexBytes, err := io.ReadAll(indexResp.Body)
	indexResp.Body.Close()
	if err != nil {
		t.Fatalf("read / body: %v", err)
	}
	if indexResp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", indexResp.StatusCode)
	}
	assertBrowserAuthSecurityHeaders(t, indexResp)

	indexHTML := string(indexBytes)
	wantMeta := `<meta name="deepseek-tui-auth" content="` + sess.URL() + `" data-state="` + sess.State() + `">`
	for _, want := range []string{
		wantMeta,
		"https://chat.deepseek.com",
		"DEEPSEEK_TUI_EXT_READY",
		"DEEPSEEK_TUI_EXT_CHECK",
		"DEEPSEEK_TUI_EXT_REDIRECT",
		"f.method=%27POST%27",
		`<form method="POST" action="/callback">`,
	} {
		if !strings.Contains(indexHTML, want) {
			t.Fatalf("SSO GET / missing %q", want)
		}
	}

	// Method checks on / and /callback.
	postRootResp, err := http.Post(sess.URL()+"/", "text/plain", nil)
	if err != nil {
		t.Fatalf("POST /: %v", err)
	}
	_, _ = io.Copy(io.Discard, postRootResp.Body)
	postRootResp.Body.Close()
	if postRootResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST / status = %d, want 405", postRootResp.StatusCode)
	}

	getCBResp, err := http.Get(sess.URL() + "/callback?state=" + url.QueryEscape(sess.State()) + "&token=abc")
	if err != nil {
		t.Fatalf("GET /callback: %v", err)
	}
	_, _ = io.Copy(io.Discard, getCBResp.Body)
	getCBResp.Body.Close()
	if getCBResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET /callback status = %d, want 405", getCBResp.StatusCode)
	}

	// State and empty-token validation on POST /callback.
	badStateResp, err := http.PostForm(sess.URL()+"/callback", url.Values{
		"state": {"wrong"},
		"token": {"tok"},
	})
	if err != nil {
		t.Fatalf("POST /callback wrong state: %v", err)
	}
	_, _ = io.Copy(io.Discard, badStateResp.Body)
	badStateResp.Body.Close()
	if badStateResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST /callback wrong state status = %d, want 400", badStateResp.StatusCode)
	}

	emptyTokResp, err := http.PostForm(sess.URL()+"/callback", url.Values{
		"state": {sess.State()},
		"token": {`{"value":""}`},
	})
	if err != nil {
		t.Fatalf("POST /callback empty token: %v", err)
	}
	_, _ = io.Copy(io.Discard, emptyTokResp.Body)
	emptyTokResp.Body.Close()
	if emptyTokResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST /callback empty token status = %d, want 400", emptyTokResp.StatusCode)
	}

	// Valid POST /callback from companion extension returns 200 JSON {"redirect":"/complete?state=..."}.
	form := url.Values{
		"state": {sess.State()},
		"token": {`{"value":"Bearer sso-ext-token","__version":0}`},
	}
	req, err := http.NewRequest(http.MethodPost, sess.URL()+"/callback", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Requested-With", "deepseek-tui-extension")
	req.Header.Set("Accept", "application/json")
	extResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("extension POST /callback: %v", err)
	}
	extBody, err := io.ReadAll(extResp.Body)
	extResp.Body.Close()
	if err != nil {
		t.Fatalf("read extension callback body: %v", err)
	}
	if extResp.StatusCode != http.StatusOK {
		t.Fatalf("extension POST /callback status = %d, want 200", extResp.StatusCode)
	}
	assertBrowserAuthSecurityHeaders(t, extResp)
	if strings.Contains(string(extBody), "sso-ext-token") {
		t.Fatal("extension JSON callback response must never include userToken")
	}

	var cbJSON struct {
		Redirect string `json:"redirect"`
	}
	if err := json.Unmarshal(extBody, &cbJSON); err != nil {
		t.Fatalf("unmarshal extension JSON: %v (%q)", err, extBody)
	}
	wantRedirect := "/complete?state=" + url.QueryEscape(sess.State())
	if cbJSON.Redirect != wantRedirect {
		t.Fatalf("redirect = %q, want %q", cbJSON.Redirect, wantRedirect)
	}

	select {
	case <-sess.Captured():
	case <-time.After(time.Second):
		t.Fatal("Captured() did not close after POST /callback")
	}

	// Second callback and GET / after capture are rejected with 410 Gone.
	dupResp, err := http.PostForm(sess.URL()+"/callback", form)
	if err != nil {
		t.Fatalf("duplicate POST /callback: %v", err)
	}
	_, _ = io.Copy(io.Discard, dupResp.Body)
	dupResp.Body.Close()
	if dupResp.StatusCode != http.StatusGone {
		t.Fatalf("duplicate POST /callback status = %d, want 410", dupResp.StatusCode)
	}
	goneRoot, err := http.Get(sess.URL() + "/")
	if err != nil {
		t.Fatalf("GET / after capture: %v", err)
	}
	_, _ = io.Copy(io.Discard, goneRoot.Body)
	goneRoot.Body.Close()
	if goneRoot.StatusCode != http.StatusGone {
		t.Fatalf("GET / after capture status = %d, want 410", goneRoot.StatusCode)
	}

	// Follow redirect to /complete, verify security code, HTTP shutdown, and Resolve().
	compResp, err := http.Get(sess.URL() + cbJSON.Redirect)
	if err != nil {
		t.Fatalf("GET /complete: %v", err)
	}
	compBytes, err := io.ReadAll(compResp.Body)
	compResp.Body.Close()
	if err != nil {
		t.Fatalf("read /complete: %v", err)
	}
	if compResp.StatusCode != http.StatusOK || !strings.Contains(string(compBytes), sess.SecurityCode()) {
		t.Fatalf("unexpected /complete response: status=%d", compResp.StatusCode)
	}
	select {
	case <-sess.HTTPDone():
	case <-time.After(2 * time.Second):
		t.Fatal("HTTP server did not shut down after /complete")
	}

	gotTok, matched, err := sess.Resolve(sess.SecurityCode())
	if !matched || err != nil || gotTok != "sso-ext-token" {
		t.Fatalf("Resolve SSO token: tok=%q matched=%v err=%v", gotTok, matched, err)
	}

	// Case 2: Non-JSON form / bookmarklet POST /callback returns 303 See Other to /complete?state=...
	sess2, err := startBrowserAuthSession(time.Minute)
	if err != nil {
		t.Fatalf("startBrowserAuthSession 2: %v", err)
	}
	defer sess2.Close()
	if err := sess2.LaunchStandardBrowser(); err != nil {
		t.Fatalf("LaunchStandardBrowser 2: %v", err)
	}

	noRedirectClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	form2 := url.Values{
		"state": {sess2.State()},
		"token": {"sso-form-token"},
	}
	formResp, err := noRedirectClient.PostForm(sess2.URL()+"/callback", form2)
	if err != nil {
		t.Fatalf("form POST /callback: %v", err)
	}
	formResp.Body.Close()
	if formResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("form POST /callback status = %d, want 303", formResp.StatusCode)
	}
	loc := formResp.Header.Get("Location")
	wantLoc := "/complete?state=" + url.QueryEscape(sess2.State())
	if loc != wantLoc || strings.Contains(loc, "sso-form-token") {
		t.Fatalf("303 Location = %q, want %q", loc, wantLoc)
	}

	comp2Resp, err := http.Get(sess2.URL() + loc)
	if err != nil {
		t.Fatalf("GET redirected /complete: %v", err)
	}
	comp2Bytes, err := io.ReadAll(comp2Resp.Body)
	comp2Resp.Body.Close()
	if err != nil {
		t.Fatalf("read redirected /complete: %v", err)
	}
	if comp2Resp.StatusCode != http.StatusOK || !strings.Contains(string(comp2Bytes), sess2.SecurityCode()) {
		t.Fatalf("unexpected redirected /complete: status=%d", comp2Resp.StatusCode)
	}

	gotTok2, matched2, err2 := sess2.Resolve(sess2.SecurityCode())
	if !matched2 || err2 != nil || gotTok2 != "sso-form-token" {
		t.Fatalf("Resolve form SSO token: tok=%q matched=%v err=%v", gotTok2, matched2, err2)
	}
}

func TestParseStealthArgsLoginSSOAndRunLoginModeSSO(t *testing.T) {
	for _, flag := range []string{"--login-sso", "-login-sso"} {
		opts, err := parseStealthArgs([]string{flag})
		if err != nil {
			t.Fatalf("parseStealthArgs(%q): %v", flag, err)
		}
		if !opts.loginSSO {
			t.Fatalf("parseStealthArgs(%q) loginSSO = false, want true", flag)
		}
	}

	origOpen := openBrowser
	openedURL := make(chan string, 1)
	openBrowser = func(rawURL string) error {
		openedURL <- rawURL
		return nil
	}
	defer func() { openBrowser = origOpen }()

	// runLoginMode respects DEEPSEEK_AUTH_METHOD=sso.
	t.Setenv("DEEPSEEK_AUTH_METHOD", "sso")
	tokenFile := filepath.Join(t.TempDir(), "deepseek.token")
	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()

	var outBuf, errBuf bytes.Buffer
	exitCh := make(chan int, 1)
	go func() {
		exitCh <- runLoginMode(pr, &outBuf, &errBuf, tokenFile)
	}()

	var localURL string
	select {
	case localURL = <-openedURL:
	case <-time.After(2 * time.Second):
		t.Fatal("openBrowser was not called by runLoginMode in SSO mode")
	}

	indexResp, err := http.Get(localURL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	indexBody, err := io.ReadAll(indexResp.Body)
	indexResp.Body.Close()
	if err != nil {
		t.Fatalf("read /: %v", err)
	}
	stateMatch := regexp.MustCompile(`data-state="([0-9a-f]+)"`).FindSubmatch(indexBody)
	if len(stateMatch) != 2 {
		t.Fatalf("could not extract data-state from SSO index HTML")
	}

	cbResp, err := http.PostForm(localURL+"/callback", url.Values{
		"state": {string(stateMatch[1])},
		"token": {`{"value":"cli-sso-token","__version":0}`},
	})
	if err != nil {
		t.Fatalf("POST /callback: %v", err)
	}
	cbBody, err := io.ReadAll(cbResp.Body)
	cbResp.Body.Close()
	if err != nil {
		t.Fatalf("read /complete: %v", err)
	}
	codeMatch := regexp.MustCompile(`DS-[A-Z0-9]{4}-[A-Z0-9]{4}-[A-Z0-9]{4}`).FindSubmatch(cbBody)
	if len(codeMatch) != 1 {
		t.Fatalf("could not extract security code from /complete HTML: %q", cbBody)
	}

	if _, err := io.WriteString(pw, string(codeMatch[0])+"\n"); err != nil {
		t.Fatalf("write security code: %v", err)
	}

	select {
	case code := <-exitCh:
		if code != 0 {
			t.Fatalf("runLoginMode SSO exit = %d, stderr = %q", code, errBuf.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runLoginMode SSO did not finish")
	}

	saved, err := os.ReadFile(tokenFile)
	if err != nil {
		t.Fatalf("read saved SSO token: %v", err)
	}
	if strings.TrimSpace(string(saved)) != "cli-sso-token" {
		t.Fatalf("saved token = %q, want cli-sso-token", saved)
	}

	// Open-browser failure in --login-sso still allows manual URL / direct token fallback.
	openBrowser = func(rawURL string) error {
		return errors.New("no xdg-open")
	}
	outBuf.Reset()
	errBuf.Reset()
	tokenFile2 := filepath.Join(t.TempDir(), "deepseek2.token")
	code := runLoginModeWithOptions(strings.NewReader("manual-sso-tok\n"), &outBuf, &errBuf, tokenFile2, true)
	if code != 0 {
		t.Fatalf("SSO openBrowser-error fallback exit = %d, stderr = %q", code, errBuf.String())
	}
	if !strings.Contains(outBuf.String(), "Could not open browser automatically") {
		t.Fatalf("expected manual URL notice, got %q", outBuf.String())
	}
}
