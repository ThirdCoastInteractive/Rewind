// Read the secret only after the user chooses what to copy. Never persist it.
export function connectionValue(kind, origin, token) {
  const url = new URL('/mcp', origin).href;
  if (kind === 'address') return url;
  if (!token) return '';
  if (kind === 'token') return token;
  if (kind === 'codex') return ['[mcp_servers.rewind]', 'url = ' + JSON.stringify(url), 'http_headers = { Authorization = ' + JSON.stringify('Bearer ' + token) + ' }'].join('\n');
  if (kind !== 'config') return '';
  const rewind = {url, headers: {Authorization: 'Bearer ' + token}};
  return JSON.stringify({mcpServers: {rewind}}, null, 2);
}

export function setupAgentConnection(panel) {
  if (!panel) return;
  const address = panel.querySelector('[data-mcp-address]');
  const manual = panel.querySelector('[data-mcp-manual]');
  const status = panel.querySelector('[data-mcp-status]');
  const token = panel.querySelector('[data-mcp-token]');
  address.value = connectionValue('address', location.origin);
  if (token || location.hash === '#connect-agent') panel.scrollIntoView({block:'start'});
  for (const button of panel.querySelectorAll('[data-mcp-copy]')) {
    button.onclick = async () => {
      const kind = button.dataset.mcpCopy;
      const text = connectionValue(kind, location.origin, kind === 'address' ? '' : token?.value);
      if (!text) return;
      manual.hidden = true;
      manual.value = '';
      try {
        await navigator.clipboard.writeText(text);
        status.textContent = kind === 'address' ? 'Server address copied.' :
          kind === 'token' ? 'Token copied.' : 'Configuration copied.';
      } catch {
        if (kind !== 'address' && !window.confirm('Copying is blocked. Show the secret on screen so you can copy it manually?')) {
          status.textContent = 'Nothing copied.';
          return;
        }
        manual.value = text;
        manual.hidden = false;
        manual.focus();
        manual.select();
        status.textContent = 'Press Ctrl+C or Command+C to copy the selected text.';
        manual.onblur = () => { manual.hidden = true; manual.value = ''; status.textContent = ''; };
      }
    };
  }
}
