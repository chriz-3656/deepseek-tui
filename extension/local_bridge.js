(() => {
  const ext = globalThis.browser || globalThis.chrome;
  const meta = document.querySelector('meta[name="deepseek-tui-auth"]');
  if (!meta || !ext || !ext.runtime || !ext.runtime.sendMessage) {
    return;
  }

  let parsedURL;
  try {
    parsedURL = new URL(meta.getAttribute('content') || '');
  } catch {
    return;
  }
  const port = Number(parsedURL.port);
  const state = (meta.getAttribute('data-state') || '').trim();
  if (
    parsedURL.protocol !== 'http:' ||
    parsedURL.hostname !== '127.0.0.1' ||
    !Number.isInteger(port) ||
    port < 1 ||
    port > 65535 ||
    !/^[0-9a-f]{16,128}$/i.test(state)
  ) {
    return;
  }

  let inFlight = false;
  let completed = false;

  window.addEventListener('message', (ev) => {
    if (
      completed ||
      inFlight ||
      ev.source !== window ||
      ev.origin !== window.location.origin ||
      !ev.data ||
      ev.data.type !== 'DEEPSEEK_TUI_EXT_CHECK'
    ) {
      return;
    }

    inFlight = true;
    ext.runtime.sendMessage(
      {
        type: 'CAPTURE_DEEPSEEK_TOKEN',
        port,
        state
      },
      (resp) => {
        inFlight = false;
        if (ext.runtime.lastError || !resp || !resp.ok) {
          return;
        }
        if (typeof resp.redirect === 'string' && resp.redirect.startsWith('/complete?')) {
          completed = true;
          window.postMessage(
            { type: 'DEEPSEEK_TUI_EXT_REDIRECT', redirect: resp.redirect },
            window.location.origin
          );
          window.location.href = resp.redirect;
        }
      }
    );
  });

  window.postMessage({ type: 'DEEPSEEK_TUI_EXT_READY' }, window.location.origin);
})();
