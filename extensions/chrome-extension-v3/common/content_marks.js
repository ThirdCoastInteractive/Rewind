(function () {
  'use strict';
  const page = typeof window !== 'undefined' ? window : self;
  if (!page.RewindCommon) return;
  const storage = (typeof browser !== 'undefined' ? browser : page.chrome)?.storage;

  function apply({showMarks, showThumbnails}) {
    if (showMarks === false) page.__rewindMarkBarController?.destroy();
    else page.RewindCommon.mountMarkBar();
    if (showThumbnails === false) page.__rewindThumbnailArchive?.destroy();
    else page.RewindCommon.mountThumbnailArchive();
  }

  if (!storage?.local?.get) {
    apply({});
    return;
  }
  async function load() {
    try {
      apply(await storage.local.get(['showMarks', 'showThumbnails']));
    } catch {
      // A page can outlive its extension context after a browser update.
    }
  }
  storage.onChanged.addListener((changes, area) => {
    if (area === 'local' && (changes.showMarks || changes.showThumbnails)) load();
  });
  load();
})();
