import test from 'node:test';
import assert from 'node:assert/strict';
import { installVideoLibrary, videoLibraryPath, videoPageRequest } from './video-library.js';

test('library filters become a videos URL and defaults stay off it', () => {
  const path = videoLibraryPath({
    scope: 'all',
    q: 'intranscript:quartering',
    searchIn: 'transcript',
    sort: 'published-newest',
    creatorId: 'kino',
    channelId: '',
    duration: 'long',
    uploader: 'KinoCasinoGaming',
    uploaderExcluded: true,
    tags: ['saved', 'live'],
    tagIds: ['tag-1'],
    dateType: 'published',
    dateFrom: '2026-08-01',
    dateTo: '',
    hasClips: true,
    hasMarkers: false,
    readyToClip: true,
    assetFilters: { context: true, transcript: false, thumbnail: false, preview: false, waveform: false, seek: false },
    page: 2,
    pageSize: 24,
  });
  const params = new URLSearchParams(path.slice(path.indexOf('?') + 1));
  assert.equal(path.startsWith('/videos?'), true);
  assert.equal(params.get('scope'), 'all');
  assert.equal(params.get('q'), 'intranscript:quartering');
  assert.equal(params.get('search_in'), 'transcript');
  assert.equal(params.get('sort'), 'published-newest');
  assert.equal(params.get('creator_id'), 'kino');
  assert.equal(params.get('duration'), 'long');
  assert.equal(params.get('uploader'), 'KinoCasinoGaming');
  assert.equal(params.get('uploaderExcluded'), 'true');
  assert.equal(params.get('tags'), 'saved,live');
  assert.equal(params.get('tagIds'), 'tag-1');
  assert.equal(params.get('dateType'), 'published');
  assert.equal(params.get('dateFrom'), '2026-08-01');
  assert.equal(params.get('hasClips'), 'true');
  assert.equal(params.get('readyToClip'), 'true');
  assert.equal(params.get('requiredAssets'), 'context');
  assert.equal(params.get('page'), '2');
  assert.equal(params.get('pageSize'), '24');
  assert.equal(params.has('channel_id'), false);
  assert.equal(params.has('hasMarkers'), false);
  assert.equal(params.has('dateTo'), false);
});

test('the tags box becomes comma-separated tags without spaces', () => {
  const path = videoLibraryPath({ tagsText: 'saved, live', tags: ['ignored'] });
  const params = new URLSearchParams(path.slice(path.indexOf('?') + 1));
  assert.equal(params.get('tags'), 'saved,live');
  assert.equal(videoLibraryPath({ tagsText: '', tags: ['saved'] }).includes('tags='), false);
});

test('a default Mine library is just /videos', () => {
  assert.equal(videoLibraryPath({
    scope: 'mine', q: '', searchIn: 'library', sort: 'newest', page: 1, pageSize: 48, assetFilters: {},
  }), '/videos');
});

test('search URLs keep an explicit date sort and omit the default relevance sort', () => {
  assert.equal(videoLibraryPath({ q: 'highlight', sort: 'relevance' }), '/videos?q=highlight');
  assert.equal(videoLibraryPath({ q: 'highlight', sort: 'newest' }), '/videos?q=highlight&sort=newest');
});

test('sync replaces the current videos entry and leaves other pages alone', () => {
  const state = {
    scope: 'mine', q: 'kino', searchIn: 'chapter', sort: 'published-newest', creatorId: 'kino', channelId: '',
    duration: '', uploader: '', uploaderExcluded: false, tags: [], tagsText: '', tagIds: [],
    dateType: 'archived', dateFrom: '', dateTo: '', hasClips: false, hasMarkers: false,
    assetFilters: {}, page: 1, pageSize: 96,
  };
  const replaced = [];
  const target = {
    rewindLive: false,
    location: { pathname: '/videos', search: '', href: 'http://localhost/videos' },
    history: { state: { rewindScroll: [0, 40] }, replaceState: (next, _title, url) => replaced.push([next, url]) },
    __dsAPI: { getPath: key => state[key] },
  };
  installVideoLibrary(target);
  target.syncVideoListUrl();
  assert.equal(replaced.length, 1);
  assert.deepEqual(replaced[0][0].rewindScroll, [0, 40]);
  const params = new URLSearchParams(replaced[0][1].split('?')[1]);
  assert.equal(params.get('q'), 'kino');
  assert.equal(params.get('search_in'), 'chapter');
  assert.equal(params.get('sort'), 'published-newest');
  assert.equal(params.get('creator_id'), 'kino');
  assert.equal(params.get('pageSize'), '96');
  target.location.pathname = '/videos/abc';
  target.location.search = '';
  target.syncVideoListUrl();
  assert.equal(replaced.length, 1);
});

test('prefetch preserves the filters without persisting a scope or leaking unrelated signals', () => {
  const state = { page: 7, q: 'the', scope: 'all', scopeChosen: true, searchIn: 'transcript',
    requiredAssets: ['preview'], assetFilters: { context: true }, tagIds: ['one'], unrelated: 'secret' };
  const request = videoPageRequest(key => state[key], 8);
  assert.equal(request.page, 8);
  assert.equal(request.scopeChosen, false);
  assert.equal(request.searchIn, 'transcript');
  assert.deepEqual(request.requiredAssets, ['preview']);
  assert.deepEqual(request.assetFilters, { context: true });
  assert.equal('unrelated' in request, false);
  assert.equal(state.page, 7);
});
