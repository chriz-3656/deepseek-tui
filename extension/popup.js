(() => {
  const ext = globalThis.browser || globalThis.chrome;
  const btn = document.getElementById('sendBtn');
  const statusEl = document.getElementById('status');

  btn.addEventListener('click', () => {
    statusEl.className = 'status';
    statusEl.textContent = 'Checking DeepSeek session...';
    ext.runtime.sendMessage({ type: 'MANUAL_CAPTURE' }, (resp) => {
      if (ext.runtime.lastError) {
        statusEl.className = 'status err';
        statusEl.textContent = ext.runtime.lastError.message || 'Extension error.';
        return;
      }
      if (resp && resp.ok) {
        statusEl.className = 'status ok';
        statusEl.textContent = 'Sent! Check the local confirmation tab.';
        return;
      }
      statusEl.className = 'status err';
      statusEl.textContent = (resp && resp.error) || 'Could not capture token.';
    });
  });
})();
