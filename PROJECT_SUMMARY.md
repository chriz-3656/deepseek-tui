# deepseek-tui — Project Summary

> Status snapshot: **2026-12-09** · Latest release: **v0.7.0** · Language: **Go 1.24+** · License: **MIT**

## 1. Project at a glance

`deepseek-tui` is a single-binary terminal client and CLI tool for DeepSeek chat. It communicates directly with DeepSeek's web backend using a browser `userToken`, requiring no headless browser, JavaScript runtime, or WASM sidecar.

The application provides:

- **Interactive Terminal UI**: Built with Bubble Tea and Lip Gloss, featuring live streaming replies, responsive layouts, and adaptive color themes;
- **3-Mode Auth & Local Browser Login**: Selectable **`[ Paste Token ]`**, **`[ Browser Login ]`** (pure-Go Chromium CDP & Firefox WebDriver BiDi auto-capture with salted SHA-256 `DS-XXXX-XXXX-XXXX` verification), and **`[ Google / SSO ]`** (zero-debug-flag standard browser + optional MV3 `extension/` companion) flows, plus `--login` / `--login-sso` CLI flags;
- **Native Proof-of-Work Engine**: Pure-Go implementation of `DeepSeekHashV1` (a custom 23-round Keccak-f[1600] permutation) solving challenges for both chat completions and file uploads in milliseconds;
- **Document & File Attachments**: Local file upload pipeline (`/api/v0/file/upload_file`) with native PoW challenge solving, terminal drag-and-drop path auto-detection, `/file <path>` TUI command, and `-f, --file` CLI flag;
- **Local Agent API Server (`--serve`)**: Pure-stdlib HTTP server exposing OpenAI Chat Completions (`/v1/chat/completions`), OpenAI Responses (`/v1/responses`), and Anthropic Messages (`/v1/messages`) with streaming/non-streaming tool calling (`<tool_call>` JSON + DeepSeek DSML) and prefix-matched session reuse;
- **Runtime Mode Toggles**: Live switches for DeepThink reasoning (`ctrl+d`, `--think` / `--no-think`) and Web Search retrieval (`ctrl+s`, `--search` / `--no-search`) with status badges in the header;
- **Mid-Stream Cancellation**: Immediate stream abortion via `esc` in the TUI without dropping prior chat turns;
- **Markdown Session Export**: Exporting full multi-turn conversation histories with collapsible `<details>` thinking blocks to standard GitHub Flavored Markdown (`e` in recent chats drawer, `-e, --export` in CLI);
- **Headless / Stealth CLI Mode**: Non-interactive prompt execution (`deepseek-tui "prompt"`) with code-only extraction filters (`-c, --code`, `-1, --first`, `-l, --lang LANG`);
- **Multi-Turn Session State**: Server-authoritative chat sessions, title tracking, parent message chaining, and a recent-chats drawer with pagination and deletion;
- **Dependency-Free Markdown Renderer**: Built-in renderer supporting headings, styled spans, task lists, GFM tables, and fenced code blocks;
- **Dedicated Test Suite**: Cleanly segregated `test/` package with extensive unit tests and end-to-end integration tests using isolated mock HTTP servers via `DEEPSEEK_BASE_URL`;
- **Cross-Platform Releases**: Pre-built static binaries for Linux, macOS, and Windows across `amd64` and `arm64`.

Repository: `https://github.com/chriz-3656/deepseek-tui`

---

## 2. What was actually built

### 2.1 Terminal UI

- **Bubble Tea Architecture**: Clean Elm-architecture model/update/view loop.
- **Alternate-Screen Viewport**:
  - Header displays active title, status spinner, and mode badges (`[think]` and `[search]`).
  - Scrollable chat viewport with smooth scrolling and auto-scroll to bottom.
  - Single-line message input with command detection.
  - Status progression tracking every stage: session creation, PoW challenge acquisition, parallel solving progress, server waiting, and token streaming.
- **Dynamic Hotkeys**:
  - `ctrl+d`: toggles DeepThink reasoning mode on / off in real time.
  - `ctrl+s`: toggles Web Search retrieval on / off in real time.
  - `esc`: cancels active response generation immediately while streaming.
  - `ctrl+r`: toggles recent chats drawer.
  - `ctrl+n`: resets active conversation and starts a fresh session.
  - `ctrl+t`: opens the 3-mode auth panel (`[ Paste Token ]`, `[ Browser Login ]`, `[ Google / SSO ]`) with `tab`/`shift+tab`/`ctrl+b` method switching, `ctrl+r` mask toggle, and `ctrl+o` SSO reopen.
- **Drag-and-Drop Auto-Formatting**:
  - Dragging and dropping a file from desktop or terminal file managers formats the input line into `/file <path> <optional prompt>`.
  - Automatically handles double quotes, single quotes, backslash-escapes, raw spaces, and `file://` URI schemes.
- **Recent Chats Drawer**:
  - Slide-over overlay with session counts, pagination (`l`), deletion (`d` then `y`), and switching (`enter`).
  - Markdown history export with `e` hotkey.

### 2.2 Native Proof-of-Work (`DeepSeekHashV1`)

Implemented in `pow.go`:

- `DeepSeekHashV1` is **not** SHA3-256 and **not** standard Keccak-256.
- Algorithm properties:
  - Keccak-f[1600] rounds 1 through 23 (23 rounds instead of standard 24);
  - SHA3-style `0x06` padding byte with `0x80` at the rate boundary;
  - 136-byte rate block;
  - 32-byte digest taken from the first four 64-bit little-endian state lanes.
- Multi-core parallel solver:
  - Runs workers up to `min(GOMAXPROCS, 8)`.
  - Divides difficulty into 1,024-nonce chunks using atomic counters.
  - Supports cancellation via `context.Context` and progress callbacks (`OnPowProgress`).
- General target support:
  - Negotiates challenges for chat completions (`/api/v0/chat/completion`).
  - Negotiates challenges for file uploads (`/api/v0/file/upload_file`).
  - Encodes the result into the base64-encoded `x-ds-pow-response` header.

### 2.3 Document & File Attachment Pipeline

Implemented across `api.go` and `main.go`:

- **Upload Endpoint**: POST to `/api/v0/file/upload_file` using `multipart/form-data`.
- **Validation**: Enforces a 50MB file size limit and prevents directory uploads.
- **PoW Negotiation**: Requests a proof-of-work challenge specifically keyed for `uploadTargetURL` (`/api/v0/file/upload_file`), solves it, and attaches the resulting `x-ds-pow-response` header.
- **Completion Attachment**: Captures the returned `file_id` and attaches it into the completion request envelope under `ref_file_ids: [file_id]`.
- **Automatic Fallback**: If an attachment is submitted without an explicit user prompt, the prompt defaults automatically to `"Analyze the attached file."`.

### 2.4 Headless / Stealth CLI Mode & Code Extraction

Implemented across `main.go` and `test/stealth_test.go`:

- **One-Shot Execution**: Running `deepseek-tui "prompt"` runs non-interactively, streams the assistant's answer directly to stdout, and exits.
- **Code-Only Output**:
  - `-c, --code`: parses incoming Markdown blocks, strips conversational prose, and prints only code bodies.
  - `-1, --first`: prints only the first matching code block.
  - `-l, --lang LANG`: filters code blocks by programming language (supports comma-separated lists and language aliases like `sh`/`bash`/`zsh`, `py`/`python`, `go`/`golang`, `ts`/`typescript`).
- **Prompt Hints**: In `-c` mode, automatically injects a prompt hint requesting a single fenced code block containing all code (`--no-hint` disables this).
- **Exit Code Standards**:
  - `0`: Successful completion.
  - `1`: General runtime error, missing authentication token, or non-existent `-f` file path.
  - `2`: Invalid CLI arguments.
  - `3`: No code block matched the requested `--lang` or `--code` filter.

### 2.5 Markdown Conversation Export

Implemented in `api.go` (`ChatHistory.ToMarkdown`) and CLI/TUI:

- **Format**:
  - Generates standard GitHub Flavored Markdown.
  - Document heading: `# <Session Title>`.
  - User turns: `### User\n\n<Prompt>`.
  - Assistant turns: `### DeepSeek`.
  - Thinking turns: `<details>\n<summary>Thinking Process</summary>\n\n<Thinking>\n\n</details>`.
  - Turn dividers: `---` separating subsequent turns.
- **Access**:
  - TUI: Press `e` on any selected chat in the recent chats drawer.
  - CLI: Run `deepseek-tui -e <session-id>` or `deepseek-tui --export <session-id>`.

### 2.6 Terminal Markdown Rendering

Implemented in `markdown.go`:

- Dependency-free block scanner parsing headings, task lists, tables, blockquotes, horizontal rules, and fenced code.
- Preserves indentation and handles tab expansion inside code blocks.
- Viewport width wrapping with styled span calculations and ANSI escape preservation.
- Single-entry reply and thinking render caching keyed by text length and terminal width.

### 2.7 Selectable Auth, Local Browser Login & Companion Extension

Implemented across `auth_browser.go`, `clientenv.go`, `main.go`, and `extension/`:

- **Persisted Auth Preference**: `loadAuthMethod` / `saveAuthMethod` store the user's selected mode (`paste`, `browser`, or `sso`) in `~/.config/deepseek.auth` (mode `0600`), overridable via `DEEPSEEK_AUTH_METHOD`.
- **Browser Login (Chromium CDP & Firefox WebDriver BiDi)**:
  - `detectDefaultBrowser` inspects OS settings (`xdg-settings` on Linux, LaunchServices on macOS, registry `UserChoice` on Windows) to prefer the matching engine (`findChromiumBrowser` for Chrome/Chromium/Edge/Brave/Vivaldi/Opera/Arc/Thorium or `findFirefoxBrowser` for Firefox/Developer Edition/Nightly/LibreWolf/Waterfox/Zen, including Flatpak/Snap), falling back to whichever supported engine is installed.
  - Pure-stdlib RFC 6455 WebSocket (`dialWS`) + loopback HTTP `/json/list` CDP client and WebDriver BiDi client (`session.new`, `browsingContext.getTree`, `script.evaluate`, `browsingContext.navigate`) capture `userToken` once signed in on `https://chat.deepseek.com` (outside `/sign_in` and `/login`), generate a 32-byte `codeSalt` + `DS-XXXX-XXXX-XXXX` security code (`sha256(codeSalt || canonicalCode)` verified via `subtle.ConstantTimeCompare`), redirect to the DeepSeek-styled local `/complete?state=...` page, and immediately shut down the HTTP server.
- **Standard Browser (`Google / SSO`) & Companion Extension (`extension/`)**:
  - `LaunchStandardBrowser` opens `http://127.0.0.1:<port>/` in the user's normal default browser with zero debugging flags so Google/Apple OAuth works without security warnings.
  - The optional Manifest V3 extension (`extension/manifest.json` supporting Chrome/Edge/Brave/Arc/Vivaldi and Firefox 121+) bridges `http://127.0.0.1/*` (`local_bridge.js`) and `chat.deepseek.com` (`background.js`) to `POST /callback` automatically, alongside bookmarklet and DevTools paste fallbacks.
- **CLI Commands**: `--login` and `--login-sso` run the browser login flow directly from the terminal and save `~/.config/deepseek.token`.

---

## 3. Release history

| Tag | Date | Highlights |
| --- | --- | --- |
| `v0.7.0` | 2026-12-09 | Local `--serve` API server (OpenAI Chat Completions, Responses, Anthropic Messages, DSML/JSON tools, session cache), 3-mode auth screen (`Paste Token`, `Browser Login` via Chromium CDP & Firefox BiDi with salted SHA-256 `/complete` security code, `Google / SSO` standard-browser mode), optional MV3 `extension/`, `--login` / `--login-sso` |
| `v0.6.0` | 2026-11-20 | File attachments (`/file/upload_file` PoW), terminal drag-and-drop auto-detection, reasoning & search toggles (`ctrl+d`, `ctrl+s`, `--think`, `--no-search`), stream cancellation (`esc`), markdown session export (`e`, `--export`), and dedicated `test/` suite |
| `v0.5.1` | 2026-11-17 | Code extraction filters (`-1, --first`, `-l, --lang`), language aliases, prompt hint injection, and exit code 3 |
| `v0.5.0` | 2026-11-17 | Non-interactive headless CLI mode (`deepseek-tui "prompt"`), code-only output (`-c, --code`), flexible flag placement |
| `v0.4.0` | 2026-11-17 | Dependency-free terminal Markdown renderer (headings, tables, lists, code fences, styled wrapping) |
| `v0.3.1` | 2026-11-17 | Per-install runtime client identity (device ID, locale, timezone, user-agent) and atomic private file storage |
| `v0.3.0` | 2026-11-17 | Masked token input with `ctrl+r` reveal/hide |
| `v0.2.0` | 2026-11-16 | Recent chats drawer: list, paginate, switch, restore history, and delete |
| `v0.1.1` | 2026-11-16 | Typed and bracketed-paste token handling |
| `v0.1.0` | 2026-11-16 | Initial Bubble Tea TUI, pure-Go `DeepSeekHashV1` PoW solver, SSE streaming, cross-platform release workflow |

---

## 4. Key fixes and evolutions

### v0.7.0
- **HTTP 200 Challenge / Token Error Surfacing**: `APIClient.Complete` detects HTTP `200 OK` JSON error payloads (`40003 INVALID_TOKEN`, `40303 CHALLENGE_REQUIRED`) instead of returning empty completions, and `--serve` maps them to proper HTTP error status codes.
- **Zero-Asset Pure-Stdlib Browser Automation**: Added pure-Go RFC 6455 WebSocket, Chromium CDP, and Firefox WebDriver BiDi clients without external module dependencies (`CGO_ENABLED=0` preserved).
- **Salted SHA-256 Token Gating & Cleanup**: Security codes (`DS-XXXX-XXXX-XXXX`) are generated only upon confirmed sign-in, verified in constant time via salted SHA-256 hashes, never expose `userToken` in URLs/HTML, and deterministically clean up spawned browser processes and temporary profile directories on `Resolve`, `esc`, `ctrl+c`, early exit, or timeout.
- **JSON `userToken` Normalization**: `normalizeToken` extracts `"value"` from DeepSeek `localStorage` JSON strings (`{"value":"..."}`), strips quotes and `Bearer ` prefixes.

### v0.6.0
- **File Upload Error Decoding**: Restructured `decodeEnvelopeData` so server business errors (`biz_code != 0`) are caught even when `biz_data` is null (e.g. unsupported file types).
- **Drag-and-Drop Path Sanitization**: Resolved raw terminal drag-and-drop inputs containing spaces, double quotes, single quotes, backslash-escapes, and `file://` URI encoding.
- **Test File Organization**: Moved all test files from root `package main` into the dedicated `test/` folder while maintaining full coverage and POSIX compliance.
- **Dynamic Test Base URL**: Added `DEEPSEEK_BASE_URL` override support to `NewAPIClient` to allow isolated mock-server end-to-end integration testing.

### v0.5.1 & v0.5.0
- **Exit Code 3 for Unmatched Code Blocks**: `-c` exits with code 3 when no code blocks match `--lang`, allowing shell scripts to detect empty matches.
- **Hint Injection**: Injected code-only system prompt hint when `-c` is passed to discourage conversational preambles.
- **Thinking Default in CLI**: Disabled thinking by default in CLI stealth queries to prevent monologue pollution on stdout.

### v0.3.1 & v0.4.0
- **Per-Install Client Identity**: Eliminated hardcoded client identifiers. Device ID, locale, timezone offset, and user-agent are derived dynamically per installation.
- **Neutral Build Metadata**: Enforced `-buildvcs=false` and `-trimpath` to prevent local build paths or commit hashes leaking into binaries.

---

## 5. API and protocol reference

### Endpoints used

| Endpoint | Method | Purpose |
| --- | --- | --- |
| `/api/v0/chat_session/create` | `POST` | Opens a new chat session (`{"agent":"chat"}`) |
| `/api/v0/chat/create_pow_challenge` | `POST` | Requests a PoW challenge (`target_path`) |
| `/api/v0/file/upload_file` | `POST` | Uploads a local document (`multipart/form-data` with PoW) |
| `/api/v0/chat/completion` | `POST` | Submits prompt, parent ID, toggles, `ref_file_ids`, and streams SSE |
| `/api/v0/chat/history_messages` | `GET` | Retrieves full message history for session export or restoration |
| `/api/v0/chat_session/fetch_page` | `GET` | Paginates through recent chat sessions |
| `/api/v0/chat_session/delete` | `POST` | Deletes a chat session |

### Headers and Identity

Requests carry the following headers:
- `Authorization: Bearer <token>`
- `x-client-platform: web`
- `x-client-version: 2.8.0`
- `x-client-bundle-id: com.deepseek.chat`
- `x-client-locale: <derived locale, e.g. en_US>`
- `x-client-timezone-offset: <offset seconds, e.g. -18000>`
- `x-device-id: <persistent UUID from ~/.config/deepseek.device>`
- `User-Agent: <derived system user agent>`
- `Origin: https://chat.deepseek.com`
- `Referer: https://chat.deepseek.com/`
- `x-ds-pow-response: <base64 payload>` (on completion and file upload)

---

## 6. Architecture and files

```
deepseek-tui/
├── main.go                     # Entry point, TUI model/update/view, auth selector, CLI mode
├── auth_browser.go             # Auth preference, Chromium CDP & Firefox BiDi, Google / SSO server
├── server.go                   # --serve HTTP server, OpenAI Chat Completions, tool parser, session cache
├── server_protocols.go         # OpenAI Responses (/v1/responses) & Anthropic Messages (/v1/messages) adapters
├── api.go                      # HTTP client, PoW submission, SSE parser, file uploads, history export
├── clientenv.go                # Runtime device ID, locale, timezone, user-agent, config paths, private files
├── markdown.go                 # Terminal Markdown renderer, inline styling, tables, code fences
├── pow.go                      # Keccak-f[1600] permutation, DeepSeekHashV1 solver
├── extension/                  # Optional MV3 companion browser extension (Chrome/Edge/Brave & Firefox 121+)
│   ├── manifest.json           # MV3 manifest with gecko compatibility settings
│   ├── local_bridge.js         # 127.0.0.1 auth page bridge content script
│   ├── background.js           # Service worker / background script reading chat.deepseek.com token
│   ├── popup.html / popup.js   # Manual trigger popup UI
│   └── README.md               # Companion extension installation & usage guide
├── Makefile                    # Build, test, cross-compile, and clean targets
├── go.mod / go.sum             # Go module definition (Go 1.24+)
├── README.md                   # User documentation, installation, and usage guide
├── CHANGELOG.md                # Detailed release notes per version
└── test/                       # Dedicated test suite directory
    ├── api_test.go             # API client, envelope parsing, PoW headers, SSE protocols
    ├── auth_browser_test.go    # Auth method persistence, CDP/BiDi/SSO mocks, salted SHA-256, --login/--login-sso
    ├── clientenv_test.go       # Device ID persistence, permissions, locale, UA derivation
    ├── main_test.go            # TUI state transitions, 3-mode auth flow, drag-and-drop, hotkey toggles
    ├── markdown_test.go        # Markdown block parsing, styling, tables, render cache
    ├── pow_test.go             # Captured DeepSeekHashV1 vectors and challenge solving
    ├── server_test.go          # OpenAI/Responses/Anthropic --serve endpoints, DSML/JSON tools, caching
    ├── stealth_test.go         # CLI flag parsing, code block extraction, language filtering
    └── e2e_test.go             # End-to-end binary execution with mock HTTP server
```

---

## 7. Build, CI, and releases

### Local compilation

```bash
# Build local binary
make build

# Run all unit and integration tests with race detector
make test

# Verify cross-compilation for all release targets
make cross
```

### GitHub Actions CI/CD

On every push to `main` and version tag (`v*`):
1. **Verification**: `go mod tidy` verification, `go vet ./...`, and `go test -race -count=1 ./...`.
2. **Static Build**: `CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="-s -w -X main.version=..." .`.
3. **Smoke Check**: Verifies `./dist/deepseek-tui-linux-amd64 --version`.
4. **Automated Publishing**: On `v*` tags, compiles 5 cross-platform targets (Linux amd64/arm64, macOS amd64/arm64, Windows amd64), computes SHA-256 checksums, and publishes assets to GitHub Releases.

---

## 8. Verification performed

- **CI Automation**:
  - Workflow run `44751313565`: `v0.6.0` release assets published.
  - Workflow run `44771940889`: `main` CI passed completely across `tidy`, `vet`, `test`, `build`, and `smoke`.
- **Test Suite Coverage**:
  - `TestDeepSeekHashV1Vectors`: Validates Keccak-23 round hash vectors against live DeepSeek captures.
  - `TestSolveCapturedChallenge`: Validates nonces against captured server challenges.
  - `TestUploadFile`: Exercises multipart form assembly, PoW negotiation, and envelope parsing.
  - `TestTUIDragAndDropAutoFormat`: Tests path unquoting, escaping, and format parsing.
  - `TestToggleThinkingAndSearchInTUI`: Validates runtime hotkey state toggling.
  - `TestStreamCancellationOnEsc`: Validates stream cancellation without state loss.
  - `TestChatHistoryToMarkdown`: Validates Markdown generation with collapsible thinking process blocks.
  - `TestCLIStealthCodeExtraction`: End-to-end integration test verifying full mock SSE stream parsing and code filtering.

---

## 9. Quick start & Key bindings

### Installation & Launch

```bash
# Using Go
go install github.com/chriz-3656/deepseek-tui@latest

# Set your token
export DEEPSEEK_TOKEN="<web userToken>"

# Launch interactive TUI
deepseek-tui
```

### CLI Command Options

| Command / Flag | Purpose |
| --- | --- |
| `deepseek-tui` | Launch the interactive Terminal User Interface |
| `deepseek-tui "prompt"` | One-shot query mode; streams response to stdout and exits |
| `-c, --code` | Output only fenced code block bodies, discarding surrounding text |
| `-1, --first` | Output only the first code block (implies `--code`) |
| `-l, --lang LANG` | Filter code blocks by language (e.g. `-l python`, `-l bash,sh`) |
| `-f, --file PATH` | Attach a local file or document to the query |
| `-e, --export ID` | Export full conversation session as Markdown to stdout |
| `--think` / `--no-think` | Enable or disable DeepThink reasoning mode |
| `--search` / `--no-search` | Enable or disable Web Search retrieval |
| `--serve [ADDR]` | Start local OpenAI / Responses / Anthropic API server (`127.0.0.1:8080`) |
| `--serve-key KEY` | Require Bearer / `X-API-Key` for `--serve` requests |
| `--login` | Sign in via local browser flow (or SSO if configured) and save `userToken` |
| `--login-sso` | Sign in via standard default browser (`Google / SSO`) and save `userToken` |
| `--token TOKEN` | DeepSeek userToken (overrides environment and config file) |
| `-h, --help` | Display help and usage instructions |
| `--version` | Print version information |

### Interactive TUI Hotkeys

| Key | Chat View | Recent Chats Drawer |
| --- | --- | --- |
| `enter` | Send message / attachment | Open selected chat |
| `ctrl+d` | Toggle DeepThink reasoning mode on / off | — |
| `ctrl+s` | Toggle Web Search retrieval on / off | — |
| `esc` | Cancel active response stream | Close drawer |
| `ctrl+r` | Open recent chats drawer | — |
| `ctrl+n` | Start a new conversation | Start a new conversation |
| `ctrl+t` | Open 3-mode auth screen | Open 3-mode auth screen |
| `up` / `down` | Scroll chat history | Navigate session list |
| `pgup` / `pgdn`| Scroll chat history | Page through session list |
| `e` | — | Export selected chat to Markdown |
| `d` then `y` | — | Delete selected chat |
| `r` | — | Refresh session list |
| `l` | — | Load more session pages |
| `ctrl+c` | Quit application | Quit application |

### Auth Screen Hotkeys

| Key | Action |
| --- | --- |
| `tab` / `shift+tab` / `ctrl+b` | Cycle auth mode (`Paste Token` / `Browser Login` / `Google / SSO`) |
| `left` / `right` | Step across auth modes (when input is empty) |
| `enter` | Open browser / verify security code / save pasted token |
| `ctrl+r` | Toggle masked input (`Paste Token`) or hide/show input |
| `ctrl+o` | Reopen local SSO page (`Google / SSO` active session) |
| `esc` | Cancel active browser session or return to chat (if already signed in) |
