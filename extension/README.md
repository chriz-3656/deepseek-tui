# deepseek-tui Login Bridge (Optional Companion Extension)

An optional Manifest V3 browser extension for **Google / SSO** mode (`[ Google / SSO ]` in the TUI or `deepseek-tui --login-sso`). It removes the need to manually click a bookmarklet or copy from DevTools while letting your browser run with **zero debugging flags**, so Google/Apple OAuth, 2FA, and CAPTCHAs work normally.

## How it works

- `local_bridge.js` only activates on `http://127.0.0.1/*` pages that include `<meta name="deepseek-tui-auth" ...>`.
- Once you finish signing in on `https://chat.deepseek.com` (outside `/sign_in` and `/login`), `background.js` reads `localStorage.getItem('userToken')`, `POST`s it strictly to `http://127.0.0.1:<port>/callback` with the one-time `state` nonce, and redirects the local tab to `/complete?state=...`.
- Zero external URLs, zero external scripts, minimal permissions (`scripting`, `tabs`, and host permissions limited to `https://chat.deepseek.com/*` and `http://127.0.0.1/*`).

## Install

### Chrome / Chromium / Edge / Brave / Arc / Vivaldi

1. Open `chrome://extensions` (or `edge://extensions` / `brave://extensions`).
2. Enable **Developer mode**.
3. Click **Load unpacked** and select this `extension/` directory.

### Firefox (121+) / LibreWolf / Waterfox / Zen

1. Open `about:debugging#/runtime/this-firefox`.
2. Click **Load Temporary Add-on…** and select `extension/manifest.json`.
