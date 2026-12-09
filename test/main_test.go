package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func TestMain(m *testing.M) {
	// Tests must never read or write the real per-user device id or auth method files.
	os.Setenv("DEEPSEEK_DEVICE_ID", "11111111-1111-4111-8111-111111111111")
	os.Setenv("DEEPSEEK_AUTH_METHOD", "paste")
	os.Exit(m.Run())
}

func TestWrapText(t *testing.T) {
	got := wrapText("alpha beta gamma delta", 11)
	want := "alpha beta\ngamma delta"
	if got != want {
		t.Fatalf("wrap = %q, want %q", got, want)
	}

	got = wrapText("abcdefghijklmnop", 5)
	if !strings.Contains(got, "\n") {
		t.Fatalf("long word was not hard-wrapped: %q", got)
	}
	for _, line := range strings.Split(got, "\n") {
		if lipgloss.Width(line) > 5 {
			t.Fatalf("line %q exceeds width", line)
		}
	}
}

func TestModelResizeAndView(t *testing.T) {
	m := newModel("test-token")
	if !strings.Contains(m.View(), "starting") {
		t.Fatalf("unexpected pre-resize view: %q", m.View())
	}

	updated, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = updated.(*model)
	if view := m.View(); !strings.Contains(view, "deepseek-tui") || !strings.Contains(view, "ready") {
		t.Fatalf("unexpected view: %q", view)
	}

	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("hello")})
	m = updated.(*model)
	if !strings.Contains(m.View(), "hello") {
		t.Fatalf("typed text missing from view")
	}

	m.messages = append(m.messages, chatMessage{kind: msgAssistant})
	m.streaming = true
	m.handleStreamEvent(streamEvent{kind: evReply, text: "streamed reply"})
	m.handleStreamEvent(streamEvent{kind: evDone})
	if view := m.View(); !strings.Contains(view, "streamed reply") {
		t.Fatalf("streamed reply missing from view: %q", view)
	}

	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlN})
	m = updated.(*model)
	if len(m.messages) != 0 || m.sessionID != "" || m.streaming {
		t.Fatalf("new chat did not reset state")
	}
}

func TestAuthAcceptsTypedAndPastedToken(t *testing.T) {
	m := newModel("")
	m.configPath = filepath.Join(t.TempDir(), "deepseek.token")

	updated, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = updated.(*model)
	if !m.authMode {
		t.Fatal("expected auth mode without a token")
	}
	if view := m.View(); !strings.Contains(view, "Connect to DeepSeek") {
		t.Fatalf("auth view missing: %q", view)
	}

	updated, _ = m.Update(tea.KeyMsg{
		Type:  tea.KeyRunes,
		Runes: []rune("pasted-token"),
		Paste: true,
	})
	m = updated.(*model)
	if got := m.authInput.Value(); got != "pasted-token" {
		t.Fatalf("pasted value = %q", got)
	}

	m.authInput.SetValue("")
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("typed-token")})
	m = updated.(*model)
	if got := m.authInput.Value(); got != "typed-token" {
		t.Fatalf("typed value = %q", got)
	}

	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(*model)
	if m.authMode {
		t.Fatal("auth mode did not exit after enter")
	}
	if m.token != "typed-token" || m.client == nil {
		t.Fatalf("token/client not set")
	}

	data, err := os.ReadFile(m.configPath)
	if err != nil {
		t.Fatalf("token file: %v", err)
	}
	if strings.TrimSpace(string(data)) != "typed-token" {
		t.Fatalf("saved token = %q", data)
	}
}

func TestRecentChatsSwitch(t *testing.T) {
	m := newModel("test-token")
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = updated.(*model)

	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	m = updated.(*model)
	if !m.recentOpen || !m.sessionsLoading {
		t.Fatalf("recent chats did not open: open=%v loading=%v", m.recentOpen, m.sessionsLoading)
	}
	if view := m.View(); !strings.Contains(view, "Recent chats") {
		t.Fatalf("recent view missing: %q", view)
	}

	updated, _ = m.Update(sessionsMsg{
		seq:     m.sessionsSeq,
		replace: true,
		sessions: []SessionInfo{
			{ID: "s1", Title: "First chat", UpdatedAt: 1782741816.158},
			{ID: "s2", Title: "Second chat", UpdatedAt: 1782740000},
		},
	})
	m = updated.(*model)
	if m.sessionsLoading || len(m.sessions) != 2 || m.sessionIndex != 0 {
		t.Fatalf("sessions not applied: %+v", m.sessions)
	}

	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	m = updated.(*model)
	if m.sessionIndex != 1 {
		t.Fatalf("selection = %d, want 1", m.sessionIndex)
	}

	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(*model)
	if !m.historyLoading || m.pendingSessionID != "s2" || cmd == nil {
		t.Fatalf("history did not start: loading=%v pending=%q cmd=%v", m.historyLoading, m.pendingSessionID, cmd)
	}

	updated, _ = m.Update(historyMsg{
		seq:       m.historySeq,
		sessionID: "s2",
		history: &ChatHistory{
			SessionID:        "s2",
			Title:            "Second chat",
			CurrentMessageID: 42,
			Messages: []HistoryMessage{
				{
					MessageID: 40,
					Role:      "USER",
					Fragments: []HistoryFragment{{Type: "REQUEST", Content: "first question"}},
				},
				{
					MessageID:       42,
					Role:            "ASSISTANT",
					Content:         "first answer",
					ThinkingContent: "first reasoning",
					Status:          "FINISHED",
				},
			},
		},
	})
	m = updated.(*model)
	if m.recentOpen || m.historyLoading {
		t.Fatal("recent chats did not close after loading history")
	}
	if m.sessionID != "s2" || m.chatTitle != "Second chat" {
		t.Fatalf("session state = %q title=%q", m.sessionID, m.chatTitle)
	}
	if m.parentID == nil || *m.parentID != 42 {
		t.Fatalf("parent id = %v", m.parentID)
	}
	if len(m.messages) != 2 || m.messages[0].text != "first question" || m.messages[1].text != "first answer" {
		t.Fatalf("messages = %+v", m.messages)
	}
	if m.messages[1].thinking != "first reasoning" {
		t.Fatalf("thinking = %q", m.messages[1].thinking)
	}
	view := m.View()
	for _, want := range []string{"first question", "first answer", "first reasoning", "Second chat"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view missing %q: %q", want, view)
		}
	}
}

func TestAuthTokenMaskedByDefaultAndTogglable(t *testing.T) {
	m := newModel("")
	m.configPath = filepath.Join(t.TempDir(), "deepseek.token")

	updated, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 30})
	m = updated.(*model)

	if m.authInput.EchoMode != textinput.EchoPassword {
		t.Fatal("token input should start masked")
	}

	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("secret-token")})
	m = updated.(*model)
	if got := m.authInput.Value(); got != "secret-token" {
		t.Fatalf("input value = %q", got)
	}

	masked := m.View()
	if strings.Contains(masked, "secret-token") {
		t.Fatal("masked view leaked the raw token")
	}
	if !strings.Contains(masked, strings.Repeat("•", 3)) {
		t.Fatal("masked view is missing the mask characters")
	}

	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	m = updated.(*model)
	if m.authInput.EchoMode != textinput.EchoNormal {
		t.Fatal("ctrl+r did not reveal the token")
	}
	if view := m.View(); !strings.Contains(view, "secret-token") {
		t.Fatal("revealed view is missing the raw token")
	}

	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	m = updated.(*model)
	if m.authInput.EchoMode != textinput.EchoPassword {
		t.Fatal("ctrl+r did not hide the token again")
	}
	if view := m.View(); strings.Contains(view, "secret-token") {
		t.Fatal("re-masked view leaked the raw token")
	}

	m.authInput.SetValue("")
	updated, _ = m.Update(tea.KeyMsg{
		Type:  tea.KeyRunes,
		Runes: []rune("pasted-secret"),
		Paste: true,
	})
	m = updated.(*model)
	if got := m.authInput.Value(); got != "pasted-secret" {
		t.Fatalf("pasted value = %q", got)
	}
	if view := m.View(); strings.Contains(view, "pasted-secret") {
		t.Fatal("masked view leaked a pasted token")
	}

	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(*model)
	if m.authInput.EchoMode != textinput.EchoPassword {
		t.Fatal("echo mode was not reset after submit")
	}
}

func TestRecentChatsDeleteCurrent(t *testing.T) {
	m := newModel("test-token")
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = updated.(*model)
	m.recentOpen = true
	m.sessions = []SessionInfo{{ID: "s1", Title: "First"}, {ID: "s2", Title: "Second"}}
	m.sessionIndex = 0
	m.sessionID = "s1"
	m.messages = []chatMessage{{kind: msgUser, text: "hello"}}

	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	m = updated.(*model)
	if !m.deleteConfirm {
		t.Fatal("delete confirmation did not open")
	}

	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	m = updated.(*model)
	if !m.deleting || m.pendingSessionID != "s1" || cmd == nil {
		t.Fatalf("delete did not start: deleting=%v pending=%q", m.deleting, m.pendingSessionID)
	}

	updated, _ = m.Update(deleteSessionMsg{seq: m.deleteSeq, sessionID: "s1"})
	m = updated.(*model)
	if m.deleting || len(m.sessions) != 1 || m.sessions[0].ID != "s2" {
		t.Fatalf("session not removed: %+v", m.sessions)
	}
	if m.sessionID != "" || len(m.messages) != 0 {
		t.Fatalf("current chat was not reset: session=%q messages=%d", m.sessionID, len(m.messages))
	}
	if !m.recentOpen || m.recentNotice != "chat deleted" {
		t.Fatalf("unexpected recent state: open=%v notice=%q", m.recentOpen, m.recentNotice)
	}
}

func TestToggleThinkingAndSearchInTUI(t *testing.T) {
	m := newModel("test-token")
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = updated.(*model)

	if !m.thinkingEnabled || !m.searchEnabled {
		t.Fatalf("expected defaults to be true, got think=%v search=%v", m.thinkingEnabled, m.searchEnabled)
	}
	if view := m.View(); !strings.Contains(view, "[think]") || !strings.Contains(view, "[search]") {
		t.Fatalf("view missing active badges: %q", view)
	}

	// Toggle thinking off
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	m = updated.(*model)
	if m.thinkingEnabled {
		t.Fatal("ctrl+d did not toggle thinking off")
	}
	if view := m.View(); !strings.Contains(view, "[think:off]") {
		t.Fatalf("view missing [think:off]: %q", view)
	}

	// Toggle search off
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = updated.(*model)
	if m.searchEnabled {
		t.Fatal("ctrl+s did not toggle search off")
	}
	if view := m.View(); !strings.Contains(view, "[search:off]") {
		t.Fatalf("view missing [search:off]: %q", view)
	}

	// Toggle thinking back on
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	m = updated.(*model)
	if !m.thinkingEnabled {
		t.Fatal("ctrl+d did not toggle thinking on")
	}
	if view := m.View(); !strings.Contains(view, "[think]") {
		t.Fatalf("view missing [think]: %q", view)
	}
}

func TestStreamCancellationOnEsc(t *testing.T) {
	m := newModel("test-token")
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = updated.(*model)

	// Simulate user prompt and entering streaming mode
	m.messages = append(m.messages, chatMessage{kind: msgUser, text: "test"})
	m.messages = append(m.messages, chatMessage{kind: msgAssistant})
	m.streaming = true
	canceled := false
	m.cancelStream = func() {
		canceled = true
	}

	// Press Esc while streaming
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(*model)

	if !canceled {
		t.Fatal("cancelStream was not invoked on Esc")
	}
	if m.cancelStream != nil {
		t.Fatal("cancelStream was not cleared")
	}

	// Receive evCanceled
	m.handleStreamEvent(streamEvent{kind: evCanceled})
	if m.streaming {
		t.Fatal("model should no longer be streaming after evCanceled")
	}
	if m.status != "canceled" {
		t.Fatalf("status = %q, want canceled", m.status)
	}
}

func TestTUIFileAttachmentCommand(t *testing.T) {
	tmp, err := os.CreateTemp("", "tui-attach-*.txt")
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	defer os.Remove(tmp.Name())
	tmp.WriteString("hello file")
	tmp.Close()

	m := newModel("test-token")
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = updated.(*model)

	// Enter /file command
	m.input.SetValue("/file " + tmp.Name() + " explain this file")
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(*model)

	if !m.streaming {
		t.Fatal("expected model to start streaming after enter")
	}
	if len(m.messages) < 2 {
		t.Fatalf("expected at least 2 messages, got %d", len(m.messages))
	}
	userMsg := m.messages[0].text
	if !strings.Contains(userMsg, "[attached: "+filepath.Base(tmp.Name())+"]") {
		t.Fatalf("expected attached badge in user message, got %q", userMsg)
	}
	if !strings.Contains(userMsg, "explain this file") {
		t.Fatalf("expected prompt in user message, got %q", userMsg)
	}
	if cmd == nil {
		t.Fatal("expected tea.Batch command to be returned")
	}

	// Test non-existent file shows status error
	m2 := newModel("test-token")
	m2.input.SetValue("/file /non/existent/file.pdf hello")
	updated2, cmd2 := m2.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m2 = updated2.(*model)
	if m2.streaming {
		t.Fatal("model should not start streaming on invalid file")
	}
	if !strings.Contains(m2.status, "file error") {
		t.Fatalf("status = %q, want file error", m2.status)
	}
	if cmd2 != nil {
		t.Fatal("command should be nil on error")
	}
}

func TestTUIDragAndDropAutoFormat(t *testing.T) {
	tmp, err := os.CreateTemp("", "tui-dnd-*.pdf")
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	defer os.Remove(tmp.Name())
	tmp.Close()

	m := newModel("test-token")
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = updated.(*model)

	// Simulate drag and drop paste of a quoted file URI
	droppedURI := "'file://" + tmp.Name() + "'"
	m.input.SetValue(droppedURI)
	// Trigger any non-enter key (such as space or cursor move)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	m = updated.(*model)

	wantPrefix := "/file " + tmp.Name() + " "
	if m.input.Value() != wantPrefix {
		t.Fatalf("input value = %q, want %q", m.input.Value(), wantPrefix)
	}
	if !strings.Contains(m.status, "attached: "+filepath.Base(tmp.Name())) {
		t.Fatalf("status = %q, want attached message", m.status)
	}
}

func TestTUIDragAndDropDirectEnter(t *testing.T) {
	tmp, err := os.CreateTemp("", "tui-dnd-enter-*.txt")
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	defer os.Remove(tmp.Name())
	tmp.WriteString("file content")
	tmp.Close()

	m := newModel("test-token")
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = updated.(*model)

	// User drops file and immediately presses Enter (without typing /file)
	m.input.SetValue("'" + tmp.Name() + "'")
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(*model)

	if !m.streaming {
		t.Fatal("expected model to start streaming after dropping file and pressing enter")
	}
	if len(m.messages) < 2 {
		t.Fatalf("expected at least 2 messages, got %d", len(m.messages))
	}
	userMsg := m.messages[0].text
	if !strings.Contains(userMsg, "[attached: "+filepath.Base(tmp.Name())+"]") {
		t.Fatalf("expected attached badge, got %q", userMsg)
	}
	if !strings.Contains(userMsg, "Analyze the attached file.") {
		t.Fatalf("expected default prompt, got %q", userMsg)
	}
	if cmd == nil {
		t.Fatal("expected tea.Batch command to be returned")
	}
}

func TestParseFileAndPromptCases(t *testing.T) {
	tmp, err := os.CreateTemp("", "test-file-*.txt")
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	defer os.Remove(tmp.Name())
	tmp.Close()

	cases := []struct {
		input      string
		wantOK     bool
		wantFile   string
		wantPrompt string
	}{
		{
			input:      tmp.Name(),
			wantOK:     true,
			wantFile:   tmp.Name(),
			wantPrompt: "Analyze the attached file.",
		},
		{
			input:      "'" + tmp.Name() + "'",
			wantOK:     true,
			wantFile:   tmp.Name(),
			wantPrompt: "Analyze the attached file.",
		},
		{
			input:      "'file://" + tmp.Name() + "'",
			wantOK:     true,
			wantFile:   tmp.Name(),
			wantPrompt: "Analyze the attached file.",
		},
		{
			input:      "'" + tmp.Name() + "' please review this code",
			wantOK:     true,
			wantFile:   tmp.Name(),
			wantPrompt: "please review this code",
		},
		{
			input:      "regular chat prompt without any files",
			wantOK:     false,
			wantPrompt: "regular chat prompt without any files",
		},
		{
			input:      "cat is a cute pet",
			wantOK:     false,
			wantPrompt: "cat is a cute pet",
		},
	}

	for _, tc := range cases {
		file, prompt, ok := parseFileAndPrompt(tc.input)
		if ok != tc.wantOK {
			t.Errorf("input=%q: ok=%v, want=%v", tc.input, ok, tc.wantOK)
		}
		if ok && file != tc.wantFile {
			t.Errorf("input=%q: file=%q, want=%q", tc.input, file, tc.wantFile)
		}
		if prompt != tc.wantPrompt {
			t.Errorf("input=%q: prompt=%q, want=%q", tc.input, prompt, tc.wantPrompt)
		}
	}
}

func TestAuthMethodSelectorToggleAndPersistence(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("DEEPSEEK_AUTH_METHOD", "")

	m := newModel("")
	m.configPath = filepath.Join(tmpHome, ".config", "deepseek.token")
	m.authConfigPath = filepath.Join(tmpHome, ".config", "deepseek.auth")

	updated, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 28})
	m = updated.(*model)

	if m.authMethod != authMethodPaste {
		t.Fatalf("default authMethod = %q, want %q", m.authMethod, authMethodPaste)
	}
	view := m.View()
	if !strings.Contains(view, "[ Paste Token ]") || !strings.Contains(view, "[ Browser Login ]") || !strings.Contains(view, "[ Google / SSO ]") {
		t.Fatalf("auth selector missing tabs from view: %q", view)
	}

	// Tab cycles paste -> browser -> sso -> paste and persists preference.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = updated.(*model)
	if m.authMethod != authMethodBrowser {
		t.Fatalf("after 1st tab authMethod = %q, want %q", m.authMethod, authMethodBrowser)
	}
	if view = m.View(); !strings.Contains(view, "Sign in to DeepSeek in your browser") {
		t.Fatalf("browser prompt missing from view: %q", view)
	}
	for _, forbidden := range []string{"localStorage", "DevTools", "bookmarklet"} {
		if strings.Contains(view, forbidden) {
			t.Fatalf("authView should not mention %q: %q", forbidden, view)
		}
	}

	// Second tab switches to sso mode.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = updated.(*model)
	if m.authMethod != authMethodSSO {
		t.Fatalf("after 2nd tab authMethod = %q, want %q", m.authMethod, authMethodSSO)
	}
	if view = m.View(); !strings.Contains(view, "Opens your regular browser with zero debugging flags") {
		t.Fatalf("sso prompt missing from view: %q", view)
	}

	// A new model instance loads the persisted sso preference.
	reloaded := newModel("")
	if reloaded.authMethod != authMethodSSO {
		t.Fatalf("reloaded authMethod = %q, want %q", reloaded.authMethod, authMethodSSO)
	}

	// Third tab wraps back to paste mode.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = updated.(*model)
	if m.authMethod != authMethodPaste {
		t.Fatalf("after 3rd tab authMethod = %q, want %q", m.authMethod, authMethodPaste)
	}

	// shift+tab wraps backward paste -> sso -> browser -> paste.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	m = updated.(*model)
	if m.authMethod != authMethodSSO {
		t.Fatalf("after shift+tab from paste authMethod = %q, want %q", m.authMethod, authMethodSSO)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	m = updated.(*model)
	if m.authMethod != authMethodBrowser {
		t.Fatalf("after 2nd shift+tab authMethod = %q, want %q", m.authMethod, authMethodBrowser)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	m = updated.(*model)
	if m.authMethod != authMethodPaste {
		t.Fatalf("after 3rd shift+tab authMethod = %q, want %q", m.authMethod, authMethodPaste)
	}

	// right/left arrows step without wrapping only when authInput is empty.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m = updated.(*model)
	if m.authMethod != authMethodBrowser {
		t.Fatalf("right arrow from paste did not select browser: %q", m.authMethod)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m = updated.(*model)
	if m.authMethod != authMethodSSO {
		t.Fatalf("right arrow from browser did not select sso: %q", m.authMethod)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m = updated.(*model)
	if m.authMethod != authMethodSSO {
		t.Fatalf("right arrow from sso should clamp to sso: %q", m.authMethod)
	}

	m.authInput.SetValue("abc")
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	m = updated.(*model)
	if m.authMethod != authMethodSSO {
		t.Fatalf("left arrow with non-empty input should not switch auth method: got %q", m.authMethod)
	}

	m.authInput.SetValue("")
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	m = updated.(*model)
	if m.authMethod != authMethodBrowser {
		t.Fatalf("left arrow from sso did not select browser: %q", m.authMethod)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	m = updated.(*model)
	if m.authMethod != authMethodPaste {
		t.Fatalf("left arrow from browser did not select paste: %q", m.authMethod)
	}
}

func TestAuthBrowserUnavailableAndLaunchError(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("DEEPSEEK_AUTH_METHOD", "")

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

	detectDefaultBrowser = func() string { return "" }
	findChromiumBrowser = func() string { return "" }
	findFirefoxBrowser = func() string { return "" }

	m := newModel("")
	m.configPath = filepath.Join(tmpDir, "deepseek.token")
	m.authConfigPath = filepath.Join(tmpDir, "deepseek.auth")
	defer m.closeAuthSession()

	updated, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 28})
	m = updated.(*model)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = updated.(*model)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(*model)

	if m.authSession != nil {
		t.Fatal("expected nil authSession when no supported browser is found")
	}
	if !strings.Contains(m.authError, errNoSupportedBrowser.Error()) {
		t.Fatalf("expected errNoSupportedBrowser, got %q", m.authError)
	}
	if m.status != "browser login unavailable" {
		t.Fatalf("status = %q, want browser login unavailable", m.status)
	}

	// Launch failure also closes session and reports a clear error.
	findChromiumBrowser = func() string { return "/fake/chromium" }
	launchChromiumBrowser = func(ctx context.Context, bin, targetURL string) (*chromiumProcess, error) {
		return nil, errors.New("spawn failed")
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(*model)
	if m.authSession != nil || !strings.Contains(m.authError, "spawn failed") {
		t.Fatalf("expected spawn failed error and nil session, authSession=%v authError=%q", m.authSession, m.authError)
	}
}

func TestAuthBrowserSessionCancelAndQuitCleanup(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("DEEPSEEK_AUTH_METHOD", "")

	cdp := startFakeCDPServer(t, "")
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
	findChromiumBrowser = func() string { return "/fake/chromium" }
	findFirefoxBrowser = func() string { return "" }
	launchChromiumBrowser = func(ctx context.Context, bin, targetURL string) (*chromiumProcess, error) {
		dir, err := os.MkdirTemp("", "deepseek-cancel-test-*")
		if err != nil {
			return nil, err
		}
		waitCh := make(chan struct{})
		var once sync.Once
		return &chromiumProcess{
			cdpHTTPBase: cdp.srv.URL,
			userDataDir: dir,
			waitCh:      waitCh,
			closeFn: func() error {
				once.Do(func() { close(waitCh) })
				return nil
			},
		}, nil
	}

	// Esc cancels active browser session when no prior token exists, then quits on second Esc.
	m := newModel("")
	m.configPath = filepath.Join(tmpDir, "deepseek.token")
	m.authConfigPath = filepath.Join(tmpDir, "deepseek.auth")
	defer m.closeAuthSession()

	updated, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 28})
	m = updated.(*model)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlB})
	m = updated.(*model)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(*model)

	sess1 := m.authSession
	if sess1 == nil {
		t.Fatal("expected active session")
	}

	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(*model)
	if !sess1.IsClosed() || m.authSession != nil || !m.authMode || cmd != nil {
		t.Fatalf("esc did not cancel session cleanly: closed=%v session=%v authMode=%v", sess1.IsClosed(), m.authSession, m.authMode)
	}

	// Esc with no active session and no token quits.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if cmd == nil {
		t.Fatal("expected tea.Quit command on second esc")
	}

	// ctrl+c closes active browser session and quits.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(*model)
	sess2 := m.authSession
	if sess2 == nil {
		t.Fatal("expected active session before ctrl+c")
	}
	updated, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	m = updated.(*model)
	if !sess2.IsClosed() || m.authSession != nil || cmd == nil {
		t.Fatalf("ctrl+c did not close session and quit: closed=%v cmd=%v", sess2.IsClosed(), cmd)
	}

	// ctrl+t from chat with existing token -> launch browser -> esc returns to chat and closes session.
	m2 := newModel("existing-token")
	m2.configPath = filepath.Join(tmpDir, "deepseek.token")
	m2.authConfigPath = filepath.Join(tmpDir, "deepseek.auth")
	defer m2.closeAuthSession()

	updated, _ = m2.Update(tea.WindowSizeMsg{Width: 90, Height: 28})
	m2 = updated.(*model)
	updated, _ = m2.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	m2 = updated.(*model)
	if !m2.authMode {
		t.Fatal("ctrl+t did not enter auth mode")
	}
	if m2.authMethod != authMethodBrowser {
		updated, _ = m2.Update(tea.KeyMsg{Type: tea.KeyTab})
		m2 = updated.(*model)
	}
	updated, _ = m2.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m2 = updated.(*model)
	sess3 := m2.authSession
	if sess3 == nil {
		t.Fatal("expected active session after ctrl+t launch")
	}

	updated, _ = m2.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m2 = updated.(*model)
	if m2.authMode || m2.authSession != nil || !sess3.IsClosed() {
		t.Fatalf("esc with existing token did not exit to chat and close session: authMode=%v closed=%v", m2.authMode, sess3.IsClosed())
	}
}

func TestAuthTUI_CDPFlowAndCleanup(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("DEEPSEEK_AUTH_METHOD", "")

	cdp := startFakeCDPServer(t, `{"value":"tui-cdp-token","__version":0}`)
	userDataDir, err := os.MkdirTemp("", "deepseek-tui-cdp-*")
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
	launchChromiumBrowser = func(ctx context.Context, bin, targetURL string) (*chromiumProcess, error) {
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

	m := newModel("")
	m.configPath = filepath.Join(tmpDir, "deepseek.token")
	m.authConfigPath = filepath.Join(tmpDir, "deepseek.auth")
	defer m.closeAuthSession()

	updated, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 28})
	m = updated.(*model)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = updated.(*model)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(*model)

	if m.authSession == nil {
		t.Fatal("expected active authSession")
	}

	// authView() must not mutate m.authInput.Width.
	widthBeforeView := m.authInput.Width
	preCaptureView := m.View()
	if m.authInput.Width != widthBeforeView {
		t.Fatalf("authView mutated authInput.Width: before=%d after=%d", widthBeforeView, m.authInput.Width)
	}
	if !strings.Contains(preCaptureView, "Browser open — sign in at chat.deepseek.com") {
		t.Fatalf("pre-capture view missing browser open notice: %q", preCaptureView)
	}

	// waitForBrowserAuth emits browserAuthEventMsg{captured: true} once CDP captures token.
	authEventMsg := waitForBrowserAuth(m.authSession)()
	updated, doneCmd := m.Update(authEventMsg)
	m = updated.(*model)
	if m.status != "login confirmed — enter security code" {
		t.Fatalf("status after capture = %q", m.status)
	}
	if doneCmd == nil {
		t.Fatal("expected waitForBrowserAuthDone cmd after capture")
	}
	if postCaptureView := m.View(); !strings.Contains(postCaptureView, "Login confirmed — paste the security code from your browser.") {
		t.Fatalf("post-capture view missing confirmation notice: %q", postCaptureView)
	}

	var navURL string
	select {
	case navURL = <-cdp.navigatedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for CDP Page.navigate")
	}
	resp, err := http.Get(navURL)
	if err != nil {
		t.Fatalf("GET /complete: %v", err)
	}
	resp.Body.Close()

	// Empty submit after capture prompts for security code; non-code and wrong code are rejected.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(*model)
	if !strings.Contains(m.authError, "security code") {
		t.Fatalf("expected security code prompt error, got %q", m.authError)
	}

	m.authInput.SetValue("not-a-code-direct-token")
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(*model)
	if !m.authMode || !strings.Contains(m.authError, "invalid security code") {
		t.Fatalf("expected invalid security code after capture, authMode=%v authError=%q", m.authMode, m.authError)
	}

	// Correct security code completes auth, closes browser, and removes temp profile.
	sess := m.authSession
	m.authInput.SetValue("  " + strings.ToLower(sess.SecurityCode()) + "  ")
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(*model)

	if m.authMode || m.authSession != nil || m.token != "tui-cdp-token" {
		t.Fatalf("TUI CDP auth did not complete: authMode=%v token=%q", m.authMode, m.token)
	}
	select {
	case <-procClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("CDP browser was not closed on completion")
	}
	if _, err := os.Stat(userDataDir); !os.IsNotExist(err) {
		t.Fatalf("userDataDir not removed on completion: err=%v", err)
	}
	saved, err := os.ReadFile(m.configPath)
	if err != nil {
		t.Fatalf("read saved token: %v", err)
	}
	if strings.TrimSpace(string(saved)) != "tui-cdp-token" {
		t.Fatalf("saved token = %q, want tui-cdp-token", saved)
	}

	// Early browser close updates TUI cleanly via browserAuthEventMsg{closed: true}.
	userDataDir2, err := os.MkdirTemp("", "deepseek-tui-cdp-early-*")
	if err != nil {
		t.Fatalf("MkdirTemp 2: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(userDataDir2) })
	cdp2 := startFakeCDPServer(t, "")
	waitCh2 := make(chan struct{})
	var closeOnce2 sync.Once
	launchChromiumBrowser = func(ctx context.Context, bin, targetURL string) (*chromiumProcess, error) {
		return &chromiumProcess{
			cdpHTTPBase: cdp2.srv.URL,
			userDataDir: userDataDir2,
			waitCh:      waitCh2,
			closeFn: func() error {
				closeOnce2.Do(func() { close(waitCh2) })
				return nil
			},
		}, nil
	}

	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	m = updated.(*model)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(*model)
	if m.authSession == nil {
		t.Fatal("expected second CDP session")
	}
	sess2 := m.authSession
	closeOnce2.Do(func() { close(waitCh2) })
	closedEvent := waitForBrowserAuth(sess2)()
	updated, _ = m.Update(closedEvent)
	m = updated.(*model)
	if m.authSession != nil || m.status != "browser login ended" || !strings.Contains(m.authError, "browser closed before sign-in completed") {
		t.Fatalf("unexpected early close handling: session=%v status=%q err=%q", m.authSession, m.status, m.authError)
	}
	if _, err := os.Stat(userDataDir2); !os.IsNotExist(err) {
		t.Fatalf("userDataDir2 not removed on early close: err=%v", err)
	}
}

func TestAuthTUI_SSOFlowAndCleanup(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("DEEPSEEK_AUTH_METHOD", "")

	origOpen := openBrowser
	var opened []string
	openBrowser = func(rawURL string) error {
		opened = append(opened, rawURL)
		return nil
	}
	defer func() { openBrowser = origOpen }()

	m := newModel("")
	m.configPath = filepath.Join(tmpDir, "deepseek.token")
	m.authConfigPath = filepath.Join(tmpDir, "deepseek.auth")
	defer m.closeAuthSession()

	updated, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 28})
	m = updated.(*model)

	// Switch to Google / SSO (paste -> browser -> sso) and launch.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = updated.(*model)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = updated.(*model)
	if m.authMethod != authMethodSSO {
		t.Fatalf("authMethod = %q, want %q", m.authMethod, authMethodSSO)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(*model)

	if m.authSession == nil || !m.authSession.IsSSO() || m.authLocalURL == "" {
		t.Fatalf("expected active SSO session, session=%v localURL=%q", m.authSession, m.authLocalURL)
	}
	if len(opened) != 1 || opened[0] != m.authLocalURL {
		t.Fatalf("opened URLs = %v, want [%s]", opened, m.authLocalURL)
	}
	if view := m.View(); !strings.Contains(view, "Local SSO page: "+m.authLocalURL) {
		t.Fatalf("SSO waiting view missing local URL: %q", view)
	}

	// ctrl+o reopens the local SSO page.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlO})
	m = updated.(*model)
	if len(opened) != 2 || opened[1] != m.authLocalURL {
		t.Fatalf("ctrl+o did not reopen SSO URL: %v", opened)
	}

	// Simulate companion extension POST /callback with JSON response.
	sess := m.authSession
	form := url.Values{
		"state": {sess.State()},
		"token": {`{"value":"tui-sso-token","__version":0}`},
	}
	req, err := http.NewRequest(http.MethodPost, sess.URL()+"/callback", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Requested-With", "deepseek-tui-extension")
	req.Header.Set("Accept", "application/json")
	cbResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /callback: %v", err)
	}
	var cbJSON struct {
		Redirect string `json:"redirect"`
	}
	if err := json.NewDecoder(cbResp.Body).Decode(&cbJSON); err != nil {
		cbResp.Body.Close()
		t.Fatalf("decode callback JSON: %v", err)
	}
	cbResp.Body.Close()
	if cbResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /callback status = %d", cbResp.StatusCode)
	}

	// Live TUI update via waitForBrowserAuth.
	evMsg := waitForBrowserAuth(sess)()
	updated, _ = m.Update(evMsg)
	m = updated.(*model)
	if m.status != "login confirmed — enter security code" {
		t.Fatalf("status after SSO callback = %q", m.status)
	}
	if view := m.View(); !strings.Contains(view, "Login confirmed — paste the security code from your browser.") {
		t.Fatalf("SSO post-capture view missing confirmation: %q", view)
	}

	// Fetch /complete so HTTP server shuts down.
	compResp, err := http.Get(sess.URL() + cbJSON.Redirect)
	if err != nil {
		t.Fatalf("GET /complete: %v", err)
	}
	compResp.Body.Close()
	select {
	case <-sess.HTTPDone():
	case <-time.After(2 * time.Second):
		t.Fatal("HTTP server did not shut down after /complete")
	}

	// Non-code and wrong code are rejected after capture.
	m.authInput.SetValue("bypass-attempt")
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(*model)
	if !m.authMode || !strings.Contains(m.authError, "invalid security code") {
		t.Fatalf("expected invalid security code, authMode=%v authError=%q", m.authMode, m.authError)
	}

	// Matching code completes auth and saves token.
	m.authInput.SetValue("  " + strings.ToLower(sess.SecurityCode()) + "  ")
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(*model)
	if m.authMode || m.authSession != nil || m.token != "tui-sso-token" {
		t.Fatalf("SSO auth did not complete: authMode=%v token=%q", m.authMode, m.token)
	}
	saved, err := os.ReadFile(m.configPath)
	if err != nil {
		t.Fatalf("read saved token: %v", err)
	}
	if strings.TrimSpace(string(saved)) != "tui-sso-token" {
		t.Fatalf("saved token = %q, want tui-sso-token", saved)
	}

	// Esc and ctrl+c clean up active SSO sessions.
	m2 := newModel("")
	m2.configPath = filepath.Join(tmpDir, "deepseek2.token")
	m2.authConfigPath = filepath.Join(tmpDir, "deepseek2.auth")
	defer m2.closeAuthSession()
	updated, _ = m2.Update(tea.WindowSizeMsg{Width: 90, Height: 28})
	m2 = updated.(*model)
	m2.setAuthMethod(authMethodSSO)
	updated, _ = m2.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m2 = updated.(*model)
	s1 := m2.authSession
	if s1 == nil {
		t.Fatal("expected active SSO session")
	}
	updated, _ = m2.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m2 = updated.(*model)
	if !s1.IsClosed() || m2.authSession != nil {
		t.Fatal("esc did not close SSO session")
	}

	updated, _ = m2.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m2 = updated.(*model)
	s2 := m2.authSession
	updated, cmd := m2.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	m2 = updated.(*model)
	if !s2.IsClosed() || m2.authSession != nil || cmd == nil {
		t.Fatal("ctrl+c did not close SSO session and quit")
	}
}
