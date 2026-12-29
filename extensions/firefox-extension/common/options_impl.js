(function (root) {
  'use strict';

  function updateInstanceLinks(serverUrl) {
    let origin = '';
    try {
      const parsed = new URL(serverUrl);
      if (parsed.protocol === 'http:' || parsed.protocol === 'https:') origin = parsed.origin;
    } catch {}
    document.querySelector('.instance-links').hidden = !origin;
    document.querySelectorAll('[data-instance-path]').forEach((link) => {
      link.setAttribute('aria-disabled', String(!origin));
      if (origin) { link.href = origin + link.dataset.instancePath; link.target = '_blank'; link.rel = 'noopener'; }
      else link.removeAttribute('href');
    });
  }

  function RewindOptionsMain(adapter, common) {
    document.addEventListener('DOMContentLoaded', () => {
      const el = Object.fromEntries(Array.from(document.querySelectorAll('[id]'), node => [node.id, node]));
      const keys = common.STORAGE_KEYS;
      const hint = el.serverHint.textContent;
      let saved = '', signedIn = false, busy = false;

      function message(text, bad = false) {
        el.saveMsg.textContent = text;
        el.saveMsg.classList.toggle('bad', bad);
        el.saveMsg.hidden = !text;
      }

      function controls() {
        const dirty = Boolean(saved && el.serverUrl.value.trim() !== saved);
        el.saveBtn.hidden = Boolean(saved && !dirty);
        el.cancelBtn.hidden = !dirty;
        el.serverHint.textContent = dirty
          ? 'Changing servers signs you out. Cookie sharing starts off on the new server.'
          : hint;
        el.saveBtn.textContent = dirty ? 'Switch server' : 'Save server';
        el.account.hidden = dirty;
        for (const button of document.querySelectorAll('button')) button.disabled = busy;
        el.serverUrl.readOnly = busy;
      }

      function status(text, state, help = '') {
        el.status.textContent = text;
        el.status.classList.toggle('bad', state === 'error');
        el.loginBtn.hidden = !saved || state === 'connected' || (state === 'error' && signedIn);
        el.logoutBtn.hidden = !signedIn;
        el.testBtn.hidden = !signedIn;
        el.accountHint.textContent = help;
        el.accountHint.hidden = !help;
      }

      async function updateStatus() {
        const {serverUrl, authToken, showMarks, showThumbnails} = await adapter.storageGet([
          keys.serverUrl, keys.authToken, 'showMarks', 'showThumbnails'
        ]);
        el.showMarks.checked = showMarks !== false;
        el.showThumbnails.checked = showThumbnails !== false;
        saved = serverUrl || '';
        signedIn = Boolean(saved && authToken);
        el.serverUrl.value = saved;
        updateInstanceLinks(saved);
        if (!saved) {
          status('Save a server address to log in.', 'empty');
          return;
        }
        if (!authToken) {
          status('Log in to connect your account.', 'login', 'A browser window will open for sign-in.');
          return;
        }
        el.status.textContent = 'Checking connection…';
        try {
          const data = await common.getStatus({serverUrl, authToken});
          if (!data?.authenticated) {
            status('Session expired. Log in again.', 'login');
            return;
          }
          const user = data.user?.username ? ' as ' + data.user.username : '';
          const jobs = Number(data.running_jobs ?? 0);
          status('Connected' + user + ' · ' + jobs + (jobs === 1 ? ' active job' : ' active jobs'), 'connected');
        } catch (err) {
          if (/\bHTTP 40[13]\b/.test(err.message)) {
            status('Session expired. Log in again.', 'login');
          } else {
            status('Connection failed. ' + err.message, 'error', 'Check your server address and network, then try again.');
          }
        }
      }

      async function run(task) {
        if (busy) return;
        busy = true;
        controls();
        message('');
        try {
          await task();
        } catch (err) {
          message(err.message || 'Something went wrong. Please try again.', true);
        } finally {
          busy = false;
          controls();
        }
      }

      async function save() {
        let serverUrl;
        try {
          serverUrl = common.normalizeServerUrl(el.serverUrl.value);
        } catch (err) {
          el.serverUrl.setAttribute('aria-invalid', 'true');
          el.serverUrl.focus();
          throw err;
        }
        const granted = await adapter.permissionsRequest({permissions: [], origins: [serverUrl + '/*']});
        if (!granted) throw new Error('Allow access to this server when prompted, then save again.');
        const values = {[keys.serverUrl]: serverUrl};
        if (saved !== serverUrl) {
          // Replace the destination and its credentials in the same storage write.
          values[keys.authToken] = '';
          values[keys.cookiesEnabledBySite] = {};
          if (saved && common.MARKS_STORAGE_KEY) {
            const marks = common.MARKS_STORAGE_KEY;
            const tombstones = common.MARKS_TOMBSTONES_KEY;
            const previous = 'rewindPending:' + saved;
            const next = 'rewindPending:' + serverUrl;
            const stored = await adapter.storageGet([marks, tombstones, next]);
            values[previous] = {marks: stored[marks] || {}, tombstones: stored[tombstones] || {}};
            values[marks] = stored[next]?.marks || {};
            values[tombstones] = stored[next]?.tombstones || {};
          }
        }
        await adapter.storageSet(values);
        await updateStatus();
        message('Server saved.');
      }

      async function login() {
        const serverUrl = saved;
        const state = common.randomHex(16);
        const url = common.buildAuthStartUrl({
          serverUrl, state, clientId: adapter.runtimeId(), redirectUrl: adapter.getRedirectURL('callback')
        });
        const responseUrl = await adapter.launchWebAuthFlow({url, interactive: true});
        const token = common.parseAuthResponseUrl({responseUrl, expectedState: state});
        const current = await adapter.storageGet([keys.serverUrl]);
        if (current.serverUrl !== serverUrl) {
          await updateStatus();
          throw new Error('Your server changed. Log in again on the new server.');
        }
        await adapter.storageSet({[keys.authToken]: token});
        await updateStatus();
      }

      async function logout() {
        const {serverUrl, authToken} = await adapter.storageGet([keys.serverUrl, keys.authToken]);
        if (serverUrl !== saved) {
          await updateStatus();
          throw new Error('Your server changed. Check the active account before logging out.');
        }
        await adapter.storageRemove([keys.authToken]);
        if (authToken) common.logout({serverUrl, authToken}).catch(() => {});
        await updateStatus();
        message('Logged out on this browser.');
      }

      el.serverUrl.addEventListener('input', () => {
        el.serverUrl.removeAttribute('aria-invalid');
        message('');
        controls();
      });
      el.serverForm.addEventListener('submit', event => {
        event.preventDefault();
        if (!el.saveBtn.hidden) run(save).then(() => {
          if (!el.account.hidden && !el.loginBtn.hidden && !el.saveMsg.classList.contains('bad')) el.loginBtn.focus();
        });
      });
      for (const toggle of [el.showMarks, el.showThumbnails]) {
        toggle.addEventListener('change', async () => {
          toggle.disabled = true;
          el.preferencesStatus.hidden = true;
          try {
            await adapter.storageSet({[toggle.id]: toggle.checked});
          } catch {
            toggle.checked = !toggle.checked;
            el.preferencesStatus.textContent = 'Could not save player controls. Try again.';
            el.preferencesStatus.classList.add('bad');
            el.preferencesStatus.hidden = false;
          } finally {
            toggle.disabled = false;
          }
        });
      }
      el.cancelBtn.addEventListener('click', () => {
        el.serverUrl.value = saved;
        el.serverUrl.removeAttribute('aria-invalid');
        controls();
        message('');
        el.serverUrl.focus();
      });
      el.testBtn.addEventListener('click', () => run(updateStatus));
      el.loginBtn.addEventListener('click', () => run(login));
      el.logoutBtn.addEventListener('click', () => run(logout));
      run(updateStatus);
    }, {once:true});
  }
  root.RewindOptionsMain = RewindOptionsMain;
})(typeof window !== 'undefined' ? window : self);
