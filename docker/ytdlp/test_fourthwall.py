"""Offline fixtures for the Fourthwall membership extractor."""

import importlib.util
from pathlib import Path
from unittest.mock import patch

from yt_dlp.utils import ExtractorError


def load():
    path = Path(__file__).with_name('fourthwall.py')
    spec = importlib.util.spec_from_file_location('rewind_fourthwall', path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


fw = load()

EMBED_URL = 'https://benavery.live/supporters/video_embeds/november-20th-2024-the-show'
EMBED_PAGE = """
<turbo-frame class="video-page" id="video_page">
<div class="video-page__video-container video-page__video-container--embed">
  <div data-controller="youtube-player" data-youtube-player-video-id-value="abc12345678"></div>
</div>
<div class="video-page__title">November 20th, 2024 | The Show</div>
</turbo-frame>
"""

PLAYER_PAGE = """
<html><head>
<meta property="og:site_name" content="Ben Avery Live">
<meta property="og:title" content="Ignored title">
<meta property="og:image" content="https://example.test/og.jpg">
<link rel="canonical" href="https://benavery.live/supporters/videos/november-5th-2025-the-show">
</head><body>
<div class="video-page" id="video_page">
<div class="video-page__meta">Nov 6, 2025</div>
<div class="video-page__title">Page title</div>
<mux-player playback-id="MNmUs00GtksB7ri02mJf5KkU400evr7NuJrECg01gWwgNWg" playback-token="aaa.bbb.ccc" metadata-video-title="November 5th, 2025 | The Show" stream-type="on-demand" poster="https://image.mux.com/thumb.jpg"></mux-player>
</div>
</body></html>
"""

LOCKED_PAGE = """
<html><body>
<turbo-frame class="video-page" id="video_page">
<div class="post-locked">
<div class="post-locked__info">5:42:56</div>
<a href="/supporters/payments/checkout/posts/173443/available_tiers">Join to access</a>
</div>
<div class="video-page__title">November 5th, 2025 | The Show</div>
</turbo-frame>
</body></html>
"""

FEED_PAGE = '<html><body><div class="post-locked">Join to access</div></body></html>'

CATALOG_PAGE = """
<a href="/supporters/videos">Videos</a>
<a class="video" data-testid="VideoCatalog.Video" href="/supporters/payments/checkout/posts/292021/available_tiers">
<div class="video__title">November 12th, 2026 | The Show</div>
</a>
<a class="video" data-testid="VideoCatalog.Video" href="/supporters/payments/checkout/posts/292021/available_tiers">
<div class="video__title">November 12th, 2026 | The Show</div>
</a>
<a class="video" data-testid="VideoCatalog.Audio" href="/supporters/payments/checkout/posts/292125/available_tiers">
<div class="video__title">Bonus audio</div>
</a>
<a href="https://benavery.live/supporters/live_streams/january-31st-2026-the-show">
<div class="video__title">January 31st, 2026 | The Show</div>
</a>
<a href="/supporters/video_embeds/november-20th-2024-the-show?ref=feed">Episode</a>
"""


def test_suitable_urls():
    assert fw.FourthwallIE.suitable('https://benavery.live/supporters/videos/173443')
    assert fw.FourthwallIE.suitable(
        'https://benavery.live/supporters/videos/november-5th-2025-the-show')
    assert fw.FourthwallIE.suitable('https://shop.example/supporters/live_streams/203217')
    assert fw.FourthwallIE.suitable(EMBED_URL)
    assert not fw.FourthwallIE.suitable('https://shop.example/supporters/video_embeds/')
    assert not fw.FourthwallIE.suitable('https://benavery.live/supporters/videos')
    assert not fw.FourthwallIE.suitable('https://www.youtube.com/watch?v=dQw4w9WgXcQ')
    assert fw.FourthwallPlaylistIE.suitable('https://benavery.live/supporters/videos')
    assert fw.FourthwallPlaylistIE.suitable('https://benavery.live/supporters/videos/')
    assert not fw.FourthwallPlaylistIE.suitable('https://benavery.live/supporters/videos/173443')
    assert fw.FourthwallCheckoutIE.suitable(
        'https://benavery.live/supporters/payments/checkout/posts/173443/available_tiers')


def test_player_uses_playback_id_and_keeps_the_token_out_of_the_id():
    captured = {}

    def fake_m3u8(self, url, video_id, ext, **kwargs):
        captured['url'] = url
        captured['id'] = video_id
        captured['query'] = kwargs.get('query')
        return [{'format_id': '0'}], {}

    def fake_page(self, url, display_id, **kwargs):
        return PLAYER_PAGE

    ie = object.__new__(fw.FourthwallIE)
    with patch.object(fw.FourthwallIE, '_download_webpage', fake_page), \
            patch.object(fw.FourthwallIE, '_extract_m3u8_formats_and_subtitles', fake_m3u8):
        info = ie._real_extract('https://benavery.live/supporters/videos/173443')

    assert info['id'] == 'MNmUs00GtksB7ri02mJf5KkU400evr7NuJrECg01gWwgNWg'
    assert info['display_id'] == '173443'
    assert 'aaa.bbb.ccc' not in info['id']
    assert captured['id'] == info['id']
    assert captured['query'] == {'token': 'aaa.bbb.ccc'}
    assert captured['url'] == f'https://stream.mux.com/{info["id"]}.m3u8'
    assert info['title'] == 'November 5th, 2025 | The Show'
    assert info['uploader'] == 'Ben Avery Live'
    assert info['channel_url'] == 'https://benavery.live'
    assert info['webpage_url'] == 'https://benavery.live/supporters/videos/november-5th-2025-the-show'
    assert info['thumbnail'] == 'https://image.mux.com/thumb.jpg'
    assert info['upload_date'] == '20251106'
    assert 'is_live' not in info
    assert 'was_live' not in info


def test_video_embed_uses_provider_and_preserves_episode():
    ie = object.__new__(fw.FourthwallIE)
    with patch.object(ie, '_download_webpage', return_value=EMBED_PAGE):
        info = ie._real_extract(EMBED_URL)
    assert info['_type'] == 'url_transparent'
    assert info['ie_key'] == 'Youtube'
    assert info['url'] == 'https://www.youtube.com/watch?v=abc12345678'
    assert info['webpage_url'] == EMBED_URL
    assert info['display_id'] == 'november-20th-2024-the-show'
    assert info['title'] == 'November 20th, 2024 | The Show'


def test_video_embed_checkout_finds_vimeo_iframe():
    page = EMBED_PAGE.replace(
        '<div data-controller="youtube-player" data-youtube-player-video-id-value="abc12345678"></div>',
        '<iframe src="https://player.vimeo.com/video/12345678"></iframe>')
    ie = object.__new__(fw.FourthwallCheckoutIE)
    with patch.object(ie, '_download_webpage', side_effect=[FEED_PAGE, FEED_PAGE, page]) as download:
        info = ie._real_extract('https://shop.example/supporters/payments/checkout/posts/123/available_tiers')
    assert download.call_args.args[0] == 'https://shop.example/supporters/video_embeds/123'
    assert info['ie_key'] == 'Vimeo'
    assert info['url'].startswith('https://player.vimeo.com/video/12345678')


def test_locked_embed_does_not_follow_other_players():
    page = LOCKED_PAGE + '<iframe src="https://www.youtube.com/embed/abc12345678"></iframe>'
    ie = object.__new__(fw.FourthwallIE)
    with patch.object(ie, '_download_webpage', return_value=page):
        try:
            ie._real_extract(EMBED_URL)
        except ExtractorError as exc:
            assert exc.expected and 'membership cookies' in str(exc)
            return
    raise AssertionError('locked embed should fail')


def test_live_stream_archive_is_not_marked_live():
    def fake_m3u8(self, url, video_id, ext, **kwargs):
        return [{'format_id': '0'}], {}

    page = PLAYER_PAGE.replace('videos/173443', 'live_streams/203217').replace(
        'stream-type="on-demand"', 'stream-type="on-demand"')
    ie = object.__new__(fw.FourthwallIE)
    with patch.object(fw.FourthwallIE, '_extract_m3u8_formats_and_subtitles', fake_m3u8):
        info = ie._from_webpage(
            'https://benavery.live/supporters/live_streams/203217',
            page, 'benavery.live', 'live_streams', '203217')
    assert info['was_live'] is True
    assert info['live_status'] == 'was_live'
    assert 'is_live' not in info


def test_open_live_stream_is_live():
    def fake_m3u8(self, url, video_id, ext, **kwargs):
        return [{'format_id': '0'}], {}

    page = PLAYER_PAGE.replace('stream-type="on-demand"', 'stream-type="live"')
    ie = object.__new__(fw.FourthwallIE)
    with patch.object(fw.FourthwallIE, '_extract_m3u8_formats_and_subtitles', fake_m3u8):
        info = ie._from_webpage(
            'https://benavery.live/supporters/videos/1',
            page, 'benavery.live', 'videos', '1')
    assert info['is_live'] is True
    assert info['live_status'] == 'is_live'


def test_locked_page_asks_for_membership_cookies():
    ie = object.__new__(fw.FourthwallIE)
    with patch.object(fw.FourthwallIE, '_download_webpage', lambda self, url, display_id, **kwargs: LOCKED_PAGE):
        try:
            ie._real_extract('https://benavery.live/supporters/videos/173443')
        except ExtractorError as exc:
            assert exc.expected is True
            assert 'membership cookies' in str(exc)
            return
    raise AssertionError('locked page should fail')


def test_catalog_skips_audio_and_duplicate_cards():
    entries = fw._catalog_entries(CATALOG_PAGE, 'benavery.live')
    urls = [entry['url'] for entry in entries]
    assert urls == [
        'https://benavery.live/supporters/videos/292021',
        'https://benavery.live/supporters/live_streams/january-31st-2026-the-show',
        EMBED_URL,
    ]
    assert entries[0]['title'] == 'November 12th, 2026 | The Show'


def test_checkout_follows_the_live_archive_when_the_video_path_is_the_feed():
    captured = {}

    def fake_page(self, url, display_id, **kwargs):
        if '/videos/' in url:
            return FEED_PAGE
        return PLAYER_PAGE

    def fake_m3u8(self, url, video_id, ext, **kwargs):
        captured['id'] = video_id
        return [{'format_id': '0'}], {}

    ie = object.__new__(fw.FourthwallCheckoutIE)
    with patch.object(fw.FourthwallCheckoutIE, '_download_webpage', fake_page), \
            patch.object(fw.FourthwallCheckoutIE, '_extract_m3u8_formats_and_subtitles', fake_m3u8):
        info = ie._real_extract(
            'https://benavery.live/supporters/payments/checkout/posts/203217/available_tiers')
    assert info['id'] == 'MNmUs00GtksB7ri02mJf5KkU400evr7NuJrECg01gWwgNWg'
    assert info['display_id'] == '203217'
    assert info['was_live'] is True
    assert captured['id'] == info['id']


def test_locked_clock():
    assert fw._clock_seconds(LOCKED_PAGE) == 5 * 3600 + 42 * 60 + 56


def main():
    test_suitable_urls()
    test_player_uses_playback_id_and_keeps_the_token_out_of_the_id()
    test_video_embed_uses_provider_and_preserves_episode()
    test_video_embed_checkout_finds_vimeo_iframe()
    test_locked_embed_does_not_follow_other_players()
    test_live_stream_archive_is_not_marked_live()
    test_open_live_stream_is_live()
    test_locked_page_asks_for_membership_cookies()
    test_catalog_skips_audio_and_duplicate_cards()
    test_checkout_follows_the_live_archive_when_the_video_path_is_the_feed()
    test_locked_clock()


if __name__ == '__main__':
    main()
