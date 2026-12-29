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

  function setLine(el, text) {
    if (!el) return;
    if (!text) {
      el.hidden = true;
      el.textContent = '';
      return;
    }
    el.hidden = false;
    el.textContent = text;
  }

  function serverHost(serverUrl) {
    try {
      return new URL(serverUrl).host || 'Not configured';
    } catch {
      return 'Not configured';
    }
  }

  function isAuthFailure(error) {
    return /\bHTTP 40[13]\b/.test(String(error?.message ?? error));
  }

  async function inspectActiveTab(adapter, common) {
    if (typeof adapter.getActiveTab !== 'function' || typeof adapter.executeScript !== 'function') {
      throw new Error('Could not read this tab');
    }
    if (typeof common.inspectPageLive !== 'function') {
      throw new Error('Could not read this tab');
    }

    const tab = await adapter.getActiveTab();
    if (!tab || tab.id == null) throw new Error('Could not read this tab');
    const result = await adapter.executeScript({ tabId: tab.id, func: common.inspectPageLive });
    if (!result || typeof result !== 'object') throw new Error('Could not read this tab');
    return {
      live: Boolean(result.live),
      title: String(result.title || ''),
      mediaUrl: String(result.mediaUrl || '')
    };
  }

  function markStatusText(common, mark) {
    const label = mark && mark.label ? String(mark.label) : '';
    if (mark && mark.status === 'clip') return 'Clip saved';
    const through = Number(mark?.playable_through ?? NaN);
    const tail = Number.isFinite(through) && typeof common.formatClockSeconds === 'function'
      ? ` · available through ${common.formatClockSeconds(through)}`
      : '';
    const base = label ? `${label} · Waiting for the video` : 'Waiting for the video';
    return base + tail;
  }

  async function readMarks(adapter, common) {
    if (!common.MARKS_STORAGE_KEY) return {};
    const stored = await adapter.storageGet([common.MARKS_STORAGE_KEY]);
    const map = stored && stored[common.MARKS_STORAGE_KEY];
    return map && typeof map === 'object' ? map : {};
  }

  async function updateMark(adapter, common, url, record, expectedBody, revision) {
    if (typeof adapter.sendMessage === 'function') {
      const result = await adapter.sendMessage({ type: 'marks:update', url, record, expectedBody, revision });
      if (result?.ok) return result.record;
    }
    const stored = await adapter.storageGet([common.MARKS_STORAGE_KEY, common.MARKS_TOMBSTONES_KEY]);
    const map = stored?.[common.MARKS_STORAGE_KEY] && typeof stored[common.MARKS_STORAGE_KEY] === 'object' ? stored[common.MARKS_STORAGE_KEY] : {};
    const tombstones = stored?.[common.MARKS_TOMBSTONES_KEY] && typeof stored[common.MARKS_TOMBSTONES_KEY] === 'object' ? stored[common.MARKS_TOMBSTONES_KEY] : {};
    if (record) {
      const incomingRevision = Number(record.revision || 0);
      if (incomingRevision > Number(tombstones[url] || 0) && incomingRevision >= Number(map[url]?.revision || 0)) map[url] = record;
    } else {
      const current = map[url];
      const sameBody = !expectedBody || JSON.stringify(current?.body) === JSON.stringify(expectedBody);
      if ((!current || sameBody) && Number(revision || 0) >= Number(current?.revision || 0)) delete map[url];
      tombstones[url] = Math.max(Number(tombstones[url] || 0), Number(revision || 0));
    }
    await adapter.storageSet({ [common.MARKS_STORAGE_KEY]: map, [common.MARKS_TOMBSTONES_KEY]: tombstones });
    return map[url] || null;
  }

  async function retryPopupMark(adapter, common, els) {
    if (els._markRetrying || typeof common.postMark !== 'function') return;
    els._markRetrying = true;
    try {
      const url = await adapter.getActiveTabUrl();
      if (!url) return;
      const map = await readMarks(adapter, common);
      const mark = map[url];
      if (!mark || mark.status !== 'waiting' || !mark.body) {
        if (mark && mark.status === 'clip') setLine(els.markStatus, markStatusText(common, mark));
        return;
      }
      setLine(els.markStatus, markStatusText(common, mark));
      const revision = Number(mark.revision || Date.now() * 1000);
      const { serverUrl, authToken } = await adapter.storageGet([
        common.STORAGE_KEYS.serverUrl,
        common.STORAGE_KEYS.authToken
      ]);
      if (!serverUrl || !authToken) return;
      const data = await common.postMark({ serverUrl, authToken, body: mark.body });
      if (data?.status === 'clip') {
        await updateMark(adapter, common, url, null, mark.body, revision);
        setLine(els.markStatus, 'Clip saved');
        return;
      }
      if (data?.status === 'waiting') {
        const updated = { ...mark, revision, playable_through: data.playable_through, reason: data.reason || '' };
        await updateMark(adapter, common, url, updated, mark.body, revision);
        setLine(els.markStatus, markStatusText(common, updated));
      }
    } catch {
      // Keep the stored mark and try again while the popup is open.
    } finally {
      els._markRetrying = false;
    }
  }

  function startMarkRetry(adapter, common, els) {
    if (els._markTimer) return;
    retryPopupMark(adapter, common, els).catch(() => {});
    els._markTimer = setInterval(() => {
      retryPopupMark(adapter, common, els).catch(() => {});
    }, 4000);
  }

  async function uploadCookiesForUrl(adapter, common, { serverUrl, authToken, url }) {
    let cookies;
    try {
      cookies = await adapter.cookiesGetAll({ url });
    } catch (e) {
      throw new Error(`Failed to read cookies (permission?): ${String(e?.message ?? e)}`);
    }

    const cookiesContent = common.cookiesToNetscape(cookies);
    if (!cookiesContent) {
      throw new Error('No cookies found for this URL');
    }

    await common.uploadCookiesContent({ serverUrl, authToken, cookiesContent });
  }


  function RewindPopupMain(adapter, common) {
    document.addEventListener('DOMContentLoaded', () => {
      const el = Object.fromEntries(Array.from(document.querySelectorAll('[id]'), node => [node.id, node]));
      const keys = common.STORAGE_KEYS;
      let tab, stream;
      const actions = [el.archiveBtn, el.loginBtn, el.retryBtn, el.progressLink];
      function action(button, text) {
        for (const candidate of actions) candidate.hidden = candidate !== button;
        button.textContent = text;
        // Keep one visible route to setup or download progress.
        el.settingsBtn.hidden = button === el.loginBtn;
        document.querySelector('[data-instance-path="/jobs"]').hidden = button === el.progressLink;
      }

      function accountRequired(configured, expired = false) {
        stream?.abort();
        clearInterval(el._markTimer);
        el._markTimer = null;
        for (const node of [el.phase, el.result, el.markStatus]) setLine(node, '');
        el.liveBadge.hidden = true;
        el.auth.textContent = 'Signed out';
        el.jobs.textContent = '';
        el.liveOpts.hidden = el.cookieOptions.hidden = true;
        el.pageStatus.textContent = configured ? 'Log in to start archiving' : 'Connect your Rewind server';
        el.guide.hidden = false;
        el.guide.textContent = configured
          ? (expired ? 'Your session ended. Log in again in extension settings.' : 'Log in with the account you use for your Rewind Library.')
          : 'Enter the address of your Rewind Library and log in. Then reopen this popup on a video.';
        action(el.loginBtn, configured ? 'Open extension settings' : 'Set up Rewind');
      }

      function updateAccount(data) {
        if (data.authenticated === false) {
          accountRequired(true, true);
          return;
        }
        if (data.user?.username) el.auth.textContent = data.user.username;
        if (data.running_jobs != null) {
          const n = Number(data.running_jobs);
          el.jobs.textContent = n === 1 ? '1 active job' : n + ' active jobs';
        }
      }

      function watchAccount() {
        if (!common.watchStatusStream) return;
        stream = new AbortController();
        const signal = stream.signal;
        const { serverUrl, authToken } = tab;
        async function watch() {
          try {
            await common.watchStatusStream({ serverUrl, authToken, signal, onStatus(data) {
              if (!signal.aborted && data) updateAccount(data);
            } });
          } catch (error) {
            if (!signal.aborted && isAuthFailure(error)) accountRequired(true, true);
          }
          if (!signal.aborted) setTimeout(() => { if (!signal.aborted) watch(); }, 3000);
        }
        watch();
      }

      function cookieState() {
        el.cookieState.textContent = el.sendCookies.checked ? 'On' : 'Off';
      }

      async function refresh() {
        stream?.abort();
        tab = null;
        el.archiveBtn.disabled = true;
        action(el.archiveBtn, 'Checking…');
        el.liveBadge.hidden = el.cookieOptions.hidden = el.liveOpts.hidden = el.connection.hidden = true;
        el.cookieOptions.open = false;
        el.site.textContent = el.jobs.textContent = el.auth.textContent = '';
        el.pageStatus.textContent = 'Checking this tab…';
        el.pageStatus.removeAttribute('title');
        for (const node of [el.guide, el.error, el.phase, el.result, el.markStatus]) setLine(node, '');
        try {
          const {serverUrl, authToken, cookiesEnabledBySite} = await adapter.storageGet([keys.serverUrl,keys.authToken,keys.cookiesEnabledBySite]);
          updateInstanceLinks(serverUrl);
          el.connection.hidden = !serverUrl;
          el.server.textContent = serverHost(serverUrl);
          if (!serverUrl || !authToken) return accountRequired(Boolean(serverUrl));

          const url = await adapter.getActiveTabUrl();
          const siteKey = common.siteKeyFromUrl(url);
          if (!siteKey || !/^https?:\/\//i.test(url)) {
            el.pageStatus.textContent = 'Open a video tab';
            setLine(el.guide, 'Browser pages and local files cannot be archived. Open a website with a video and try again.');
            el.archiveBtn.hidden = true;
            return;
          }
          el.site.textContent = new URL(url).hostname;
          const [inspect, status] = await Promise.all([
            inspectActiveTab(adapter, common).catch(() => null),
            common.getStatus({ serverUrl, authToken, siteKey })
          ]);
          if (!status?.authenticated) return accountRequired(true, true);
          el.auth.textContent = 'Connected';
          updateAccount(status);
          if (!inspect) {
            el.pageStatus.textContent = 'Could not read this page';
            setLine(el.guide, 'Reload the video tab and try again. Some sites restrict extensions.');
            action(el.retryBtn, 'Check tab again');
            return;
          }
          tab = {serverUrl, authToken, siteKey, url, inspect};
          el.liveBadge.hidden = el.liveOpts.hidden = !inspect.live;
          el.kickHint.hidden = siteKey !== 'kick.com';
          el.liveFromStart.checked = false;
          el.waitMinutes.value = '0';
          el.pageStatus.textContent = inspect.title || (inspect.live ? 'Live stream' : 'Current tab');
          el.pageStatus.title = el.pageStatus.textContent;
          el.cookieOptions.hidden = false;
          el.sendCookies.checked = Boolean(cookiesEnabledBySite?.[siteKey]);
          el.cookieCount.textContent = String(status.cookie_count ?? '—');
          cookieState();
          el.archiveBtn.disabled = false;
          action(el.archiveBtn, inspect.live ? 'Archive live stream' : 'Archive video');
          watchAccount();
          startMarkRetry(adapter, common, el);
        } catch (err) {
          if (isAuthFailure(err)) return accountRequired(true, true);
          el.pageStatus.textContent = 'Could not connect';
          setLine(el.error, 'Check your server address and connection, then try again. ' + err.message);
          action(el.retryBtn, 'Try again');
        }
      }

      async function archive() {
        if (!tab || el.archiveBtn.disabled) return;
        const {serverUrl, authToken, siteKey, url, inspect} = tab;
        if (inspect.live && !el.waitMinutes.reportValidity()) return;
        el.archiveBtn.disabled = el.sendCookies.disabled = el.waitMinutes.disabled = el.liveFromStart.disabled = true;
        setLine(el.error, '');
        el.archiveBtn.textContent = 'Archiving…';
        try {
          const [stored, active] = await Promise.all([adapter.storageGet([keys.serverUrl,keys.authToken,keys.cookiesEnabledBySite]), adapter.getActiveTabUrl()]);
          if (stored.serverUrl !== serverUrl || stored.authToken !== authToken || active !== url) {
            await refresh();
            setLine(el.guide, 'The tab or account changed. Review it before archiving.');
            return;
          }
          if (el.sendCookies.checked && stored.cookiesEnabledBySite?.[siteKey]) {
            setLine(el.cookieLine, 'Sending cookies…');
            await uploadCookiesForUrl(adapter, common, {serverUrl, authToken, url});
          }
          const data = await common.archiveUrl({
            serverUrl, authToken, url,
            live_from_start: inspect.live && el.liveFromStart.checked,
            wait_for_video: inspect.live ? Number(el.waitMinutes.value) * 60 : 0,
            media_url: inspect.live ? inspect.mediaUrl : ''
          });
          el.liveOpts.hidden = el.cookieOptions.hidden = true;
          setLine(el.phase, 'Queued');
          setLine(el.result, data?.reused ? 'Already queued for download.' : 'Queued for download.');
          el.progressLink.href = serverUrl + '/jobs';
          action(el.progressLink, 'View downloads');
          el.progressLink.focus();
          adapter.sendMessage?.({type:'badge:update'})?.catch(() => {});
        } catch (err) {
          if (isAuthFailure(err)) return accountRequired(true, true);
          setLine(el.error, 'Could not archive. ' + err.message);
          el.archiveBtn.disabled = false;
          el.archiveBtn.textContent = 'Try again';
        } finally {
          setLine(el.cookieLine, '');
          el.sendCookies.disabled = el.waitMinutes.disabled = el.liveFromStart.disabled = false;
        }
      }

      async function toggleCookies() {
        const {serverUrl,siteKey} = tab;
        const checked = el.sendCookies.checked;
        el.sendCookies.disabled = el.archiveBtn.disabled = true;
        setLine(el.error, '');
        try {
          if (checked && !await adapter.permissionsRequest({permissions:['cookies'],origins:common.originsForSiteKey(siteKey)})) {
            throw new Error('Permission denied. You can still archive without cookies.');
          }
          const stored = await adapter.storageGet([keys.serverUrl, keys.cookiesEnabledBySite]);
          if (stored.serverUrl !== serverUrl) throw new Error('Server changed. Reopen Rewind to update cookie settings.');
          const map = {...stored.cookiesEnabledBySite};
          if (checked) map[siteKey] = true;
          else delete map[siteKey];
          await adapter.storageSet({[keys.cookiesEnabledBySite]:map});
        } catch (err) {
          el.sendCookies.checked = !checked;
          setLine(el.error, err.message);
        } finally {
          cookieState();
          el.sendCookies.disabled = el.archiveBtn.disabled = false;
        }
      }

      function settings() {
        adapter.openOptionsPage().catch(error => setLine(el.error, 'Could not open settings. ' + error.message));
      }
      el.settingsBtn.addEventListener('click', settings);
      el.loginBtn.addEventListener('click', settings);
      el.archiveBtn.addEventListener('click', archive);
      el.retryBtn.addEventListener('click', refresh);
      el.sendCookies.addEventListener('change', toggleCookies);
      window.addEventListener('pagehide', () => {
        stream?.abort();
        clearInterval(el._markTimer);
      });
      refresh();
    }, {once:true});
  }
  root.RewindPopupMain = RewindPopupMain;
})(typeof window !== 'undefined' ? window : self);
