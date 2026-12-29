(function (root) {
  'use strict';

  function RewindBackgroundMain(adapter, common) {
    const ext = adapter.ext;
    let markUpdates = Promise.resolve();

    const onInstalled = ext?.runtime?.onInstalled;
    const onStartup = ext?.runtime?.onStartup;

    if (onInstalled?.addListener) {
      onInstalled.addListener(async () => {
        await common.ensureStatusAlarm(adapter);
        await common.updateBadge(adapter);
      });
    }

    if (onStartup?.addListener) {
      onStartup.addListener(async () => {
        await common.ensureStatusAlarm(adapter);
        await common.updateBadge(adapter);
      });
    }

    if (ext?.alarms?.onAlarm?.addListener) {
      ext.alarms.onAlarm.addListener(async (alarm) => {
        if (alarm?.name === common.ALARM_NAME) {
          await common.updateBadge(adapter);
        }
      });
    }

    if (ext?.storage?.onChanged?.addListener) {
      ext.storage.onChanged.addListener(async (changes, area) => {
        if (area !== 'local') return;
        if (changes?.[common.STORAGE_KEYS.serverUrl] || changes?.[common.STORAGE_KEYS.authToken]) {
          await common.updateBadge(adapter);
        }
      });
    }

    if (ext?.runtime?.onMessage?.addListener) {
      ext.runtime.onMessage.addListener((message, sender, sendResponse) => {
        (async () => {
          if (message?.type === 'badge:update') {
            await common.updateBadge(adapter);
            sendResponse?.({ ok: true });
            return;
          }
          if (message?.type === 'archive:url' && typeof message.url === 'string') {
            try {
              const url = message.url.trim();
              if (!url || typeof common.archiveUrl !== 'function') {
                sendResponse?.({ ok: false, error: 'Could not archive this video' });
                return;
              }
              const { serverUrl, authToken } = await adapter.storageGet([
                common.STORAGE_KEYS.serverUrl,
                common.STORAGE_KEYS.authToken
              ]);
              if (!serverUrl || !authToken) {
                sendResponse?.({ ok: false, error: 'Log in on the Rewind extension' });
                return;
              }
              const data = await common.archiveUrl({ serverUrl, authToken, url });
              sendResponse?.({ ok: true, data });
            } catch (e) {
              sendResponse?.({ ok: false, error: String(e?.message ?? e) });
            }
            return;
          }
          if (message?.type === 'marks:post' && typeof common.postMark === 'function') {
            try {
              const { serverUrl, authToken } = await adapter.storageGet([
                common.STORAGE_KEYS.serverUrl,
                common.STORAGE_KEYS.authToken
              ]);
              if (!serverUrl || !authToken) {
                sendResponse?.({ ok: false, error: 'Log in on the Rewind extension' });
                return;
              }
              const data = await common.postMark({ serverUrl, authToken, body: message.body });
              sendResponse?.({ ok: true, data });
            } catch (e) {
              sendResponse?.({ ok: false, error: String(e?.message ?? e) });
            }
            return;
          }
          if (message?.type === 'marks:update' && typeof message.url === 'string') {
            const update = async () => {
              const key = common.MARKS_STORAGE_KEY;
              const tombstoneKey = common.MARKS_TOMBSTONES_KEY;
              const stored = await adapter.storageGet([key, tombstoneKey]);
              const map = stored?.[key] && typeof stored[key] === 'object' ? stored[key] : {};
              const tombstones = stored?.[tombstoneKey] && typeof stored[tombstoneKey] === 'object' ? stored[tombstoneKey] : {};
              const current = map[message.url];
              if (message.record == null) {
                const revision = Number(message.revision || 0);
                const sameBody = !message.expectedBody || JSON.stringify(current?.body) === JSON.stringify(message.expectedBody);
                if ((!current || sameBody) && revision >= Number(current?.revision || 0)) {
                  delete map[message.url];
                }
                tombstones[message.url] = Math.max(Number(tombstones[message.url] || 0), revision);
              } else {
                const incoming = message.record;
                const currentRevision = Number(current?.revision || 0);
                const incomingRevision = Number(incoming.revision || 0);
                if (incomingRevision > Number(tombstones[message.url] || 0) && incomingRevision >= currentRevision) map[message.url] = incoming;
              }
              await adapter.storageSet({ [key]: map, [tombstoneKey]: tombstones });
              return map[message.url] || null;
            };
            markUpdates = markUpdates.then(update, update);
            try {
              const record = await markUpdates;
              sendResponse?.({ ok: true, record });
            } catch (e) {
              sendResponse?.({ ok: false, error: String(e?.message ?? e) });
            }
            return;
          }
          sendResponse?.({ ok: false });
        })();
        return true;
      });
    }

    // Ensure we start polling even if install/startup events didn't fire (manual reload, etc.)
    common.ensureStatusAlarm(adapter).catch(() => {});
    common.updateBadge(adapter).catch(() => {});
  }

  root.RewindBackgroundMain = RewindBackgroundMain;
})(typeof window !== 'undefined' ? window : self);
