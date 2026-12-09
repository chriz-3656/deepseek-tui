const ext = globalThis.browser || globalThis.chrome;

function isValidPort(port) {
  return Number.isInteger(port) && port >= 1 && port <= 65535;
}

function isValidState(state) {
  return typeof state === 'string' && /^[0-9a-f]{16,128}$/i.test(state);
}

function hasUsableToken(raw) {
  if (typeof raw !== 'string') {
    return false;
  }
  const trimmed = raw.trim();
  if (!trimmed) {
    return false;
  }
  if (trimmed.startsWith('{')) {
    try {
      const parsed = JSON.parse(trimmed);
      if (parsed && typeof parsed === 'object' && 'value' in parsed) {
        return typeof parsed.value === 'string' && parsed.value.trim().length > 0;
      }
    } catch {
      return false;
    }
  }
  return true;
}

function readDeepSeekUserToken() {
  try {
    return window.localStorage.getItem('userToken') || '';
  } catch {
    return '';
  }
}

function readLocalAuthMeta() {
  const meta = document.querySelector('meta[name="deepseek-tui-auth"]');
  if (!meta) {
    return null;
  }
  return {
    content: meta.getAttribute('content') || '',
    state: meta.getAttribute('data-state') || ''
  };
}

async function captureAndSend(port, state) {
  if (!isValidPort(port) || !isValidState(state)) {
    return { ok: false, error: 'Invalid loopback target or state.' };
  }

  const tabs = await ext.tabs.query({ url: ['https://chat.deepseek.com/*'] });
  for (const tab of tabs) {
    if (!tab.id || !tab.url) {
      continue;
    }
    let parsed;
    try {
      parsed = new URL(tab.url);
    } catch {
      continue;
    }
    if (
      parsed.origin !== 'https://chat.deepseek.com' ||
      parsed.pathname.startsWith('/sign_in') ||
      parsed.pathname.startsWith('/login')
    ) {
      continue;
    }

    let results;
    try {
      results = await ext.scripting.executeScript({
        target: { tabId: tab.id },
        func: readDeepSeekUserToken
      });
    } catch {
      continue;
    }

    const rawToken = results && results[0] ? results[0].result : '';
    if (!hasUsableToken(rawToken)) {
      continue;
    }

    const body = new URLSearchParams({
      state,
      token: rawToken
    }).toString();

    const resp = await fetch(`http://127.0.0.1:${port}/callback`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/x-www-form-urlencoded',
        'X-Requested-With': 'deepseek-tui-extension',
        Accept: 'application/json'
      },
      body
    });

    if (!resp.ok) {
      return { ok: false, error: `Local callback failed (${resp.status}).` };
    }
    const payload = await resp.json();
    if (payload && typeof payload.redirect === 'string' && payload.redirect.startsWith('/complete?')) {
      return { ok: true, redirect: payload.redirect };
    }
    return { ok: false, error: 'Unexpected local callback response.' };
  }

  return { ok: false, error: 'Sign in on https://chat.deepseek.com first.' };
}

async function handleManualCapture() {
  const localTabs = await ext.tabs.query({ url: ['http://127.0.0.1/*'] });
  for (const tab of localTabs) {
    if (!tab.id || !tab.url) {
      continue;
    }
    let results;
    try {
      results = await ext.scripting.executeScript({
        target: { tabId: tab.id },
        func: readLocalAuthMeta
      });
    } catch {
      continue;
    }
    const meta = results && results[0] ? results[0].result : null;
    if (!meta || !meta.content || !meta.state) {
      continue;
    }
    let parsedURL;
    try {
      parsedURL = new URL(meta.content);
    } catch {
      continue;
    }
    const port = Number(parsedURL.port);
    if (parsedURL.protocol !== 'http:' || parsedURL.hostname !== '127.0.0.1' || !isValidPort(port)) {
      continue;
    }

    const result = await captureAndSend(port, meta.state.trim());
    if (result.ok && result.redirect) {
      await ext.tabs.update(tab.id, { url: `http://127.0.0.1:${port}${result.redirect}` });
      return { ok: true };
    }
    return result;
  }

  return { ok: false, error: 'Open the deepseek-tui Google / SSO local page first.' };
}

ext.runtime.onMessage.addListener((msg, _sender, sendResponse) => {
  if (!msg || typeof msg !== 'object') {
    return false;
  }
  if (msg.type === 'CAPTURE_DEEPSEEK_TOKEN') {
    captureAndSend(Number(msg.port), msg.state)
      .then(sendResponse)
      .catch((err) => sendResponse({ ok: false, error: String(err) }));
    return true;
  }
  if (msg.type === 'MANUAL_CAPTURE') {
    handleManualCapture()
      .then(sendResponse)
      .catch((err) => sendResponse({ ok: false, error: String(err) }));
    return true;
  }
  return false;
});
