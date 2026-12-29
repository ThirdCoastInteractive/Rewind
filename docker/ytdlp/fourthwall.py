"""Fourthwall membership videos, including benavery.live.

A member page renders a Mux player or an embedded video. Rewind
already passes the Netscape cookie jar, so a signed-in member archive
uses those cookies. A locked page has no player and stops here.
"""

from __future__ import annotations

import re
from urllib.parse import urlparse

from yt_dlp.extractor.common import InfoExtractor
from yt_dlp.extractor.vimeo import VimeoIE
from yt_dlp.extractor.youtube import YoutubeIE
from yt_dlp.utils import (
    ExtractorError,
    extract_attributes,
    filter_dict,
    get_element_html_by_class,
    unified_strdate,
    url_or_none,
)

_PLAYER_RE = re.compile(r'<mux-(?:player|video)\b[^>]*>', re.IGNORECASE)
_EPISODE_KINDS = ('videos', 'live_streams', 'video_embeds')
_EPISODE_PATH = rf'/supporters/(?P<kind>{"|".join(_EPISODE_KINDS)})/(?P<id>[^"?#/]+)'
_EPISODE_HREF_RE = re.compile(_EPISODE_PATH, re.IGNORECASE)
_CHECKOUT_HREF_RE = re.compile(
    r'/supporters/payments/checkout/posts/(?P<id>\d+)/',
    re.IGNORECASE)
_ANCHOR_RE = re.compile(r'<a\b[^>]*>[\s\S]*?</a>', re.IGNORECASE)
_TITLE_RE = re.compile(r'class="video(?:-page)?__title"[^>]*>\s*([^<]+)')
_DURATION_RE = re.compile(
    r'class="post-locked__info"[\s\S]{0,500}?(\d+):(\d{2}):(\d{2})')
_META_RE = re.compile(r'class="video-page__meta"[^>]*>\s*([^<]+)')
_CANONICAL_RE = re.compile(
    r'<link[^>]+rel="canonical"[^>]+href="([^"]+)"', re.IGNORECASE)
_META_TAG_RE = re.compile(r'<meta\b[^>]*>', re.IGNORECASE)

_MEMBERS_ONLY = (
    'This Fourthwall video is for members. '
    'Add the membership cookies and try again.'
)


def _text(value):
    return re.sub(r'\s+', ' ', value or '').strip()


def _clock_seconds(webpage):
    match = _DURATION_RE.search(webpage or '')
    if not match:
        return None
    hours, minutes, seconds = (int(part) for part in match.groups())
    if minutes > 59 or seconds > 59:
        return None
    return hours * 3600 + minutes * 60 + seconds


def _player(webpage):
    for tag in _PLAYER_RE.findall(webpage or ''):
        attrs = extract_attributes(tag)
        raw_id = attrs.get('playback-id') or ''
        playback_id = raw_id.partition('?')[0].strip()
        if not playback_id:
            continue
        token = (attrs.get('playback-token') or '').strip()
        return {
            'playback_id': playback_id,
            'token': token,
            'title': _text(attrs.get('metadata-video-title')),
            'poster': url_or_none(attrs.get('poster')),
            'stream_type': (attrs.get('stream-type') or '').strip().lower(),
        }
    return None


def _meta_content(webpage, prop):
    wanted = prop.lower()
    for tag in _META_TAG_RE.findall(webpage or ''):
        attrs = extract_attributes(tag)
        key = (attrs.get('property') or attrs.get('name') or '').lower()
        if key == wanted:
            return _text(attrs.get('content')) or None
    return None


def _embedded_video(url, container):
    video_id = re.search(r'''\bdata-youtube-player-video-id-value=["']([\w-]{11})["']''', container)
    if video_id:
        return f'https://www.youtube.com/watch?v={video_id.group(1)}', YoutubeIE
    for ie in (YoutubeIE, VimeoIE):
        embed_url = next(ie._extract_embed_urls(url, container), None)
        if embed_url:
            return embed_url, ie
    return None


def _is_video_page(webpage):
    page = webpage or ''
    lowered = page.lower()
    return 'video-page' in lowered or '<mux-player' in lowered or '<mux-video' in lowered


def _catalog_entries(webpage, host):
    seen = set()
    entries = []
    for block in _ANCHOR_RE.findall(webpage or ''):
        if 'VideoCatalog.Audio' in block:
            continue
        open_tag = block[:block.find('>') + 1]
        is_video_card = 'VideoCatalog.Video' in open_tag
        href = extract_attributes(open_tag).get('href') or ''
        episode = _EPISODE_HREF_RE.search(href)
        checkout = _CHECKOUT_HREF_RE.search(href)
        if episode:
            kind, display_id = episode.group('kind'), episode.group('id')
        elif is_video_card and checkout:
            kind, display_id = 'videos', checkout.group('id')
        else:
            continue
        url = f'https://{host}/supporters/{kind}/{display_id}'
        if url in seen:
            continue
        seen.add(url)
        title_match = _TITLE_RE.search(block)
        entries.append({
            'url': url,
            'id': display_id,
            'title': _text(title_match.group(1)) if title_match else None,
        })
    return entries


class FourthwallIE(InfoExtractor):
    _VALID_URL = r'https?://(?P<host>[^/?#]+)' + _EPISODE_PATH
    IE_NAME = 'fourthwall'
    IE_DESC = 'Fourthwall membership video'

    def _real_extract(self, url):
        match = self._match_valid_url(url)
        host = match.group('host')
        kind = match.group('kind')
        display_id = match.group('id')
        webpage = self._download_webpage(url, display_id)
        if not _is_video_page(webpage):
            raise ExtractorError(
                'Fourthwall did not return a video page for this URL', expected=True)
        return self._from_webpage(url, webpage, host, kind, display_id)

    def _from_webpage(self, url, webpage, host, kind, display_id):
        # Restrict player discovery to the episode when other cards are present.
        container = get_element_html_by_class('video-page__video-container', webpage)
        player = _player(container or webpage)
        embed = None
        if not player:
            if 'post-locked' in (container or webpage) or 'Join to access' in (container or webpage):
                raise ExtractorError(_MEMBERS_ONLY, expected=True)
            if kind == 'video_embeds' and container:
                embed = _embedded_video(url, container)
            if not embed:
                raise ExtractorError('This Fourthwall page has no supported player', expected=True)

        title = player['title'] if player else None
        if not title:
            title_match = _TITLE_RE.search(webpage)
            title = _text(title_match.group(1)) if title_match else None
        if not title:
            title = _meta_content(webpage, 'og:title')
        uploader = _meta_content(webpage, 'og:site_name')
        canonical = _CANONICAL_RE.search(webpage)
        thumbnail = (player and player['poster']) or url_or_none(_meta_content(webpage, 'og:image'))
        meta_match = _META_RE.search(webpage)
        upload_date = unified_strdate(_text(meta_match.group(1))) if meta_match else None
        root = f'{urlparse(url).scheme or "https"}://{host}'

        info = {
            'display_id': display_id,
            'title': title,
            'thumbnail': thumbnail,
            'uploader': uploader,
            'channel': uploader,
            'channel_id': host,
            'channel_url': root,
            'uploader_url': root,
            'webpage_url': canonical.group(1) if canonical else url,
            'duration': _clock_seconds(webpage),
            'upload_date': upload_date,
        }
        if embed:
            embed_url, ie = embed
            return self.url_result(embed_url, ie, url_transparent=True, **info)

        playback_id = player['playback_id']
        formats, subtitles = self._extract_m3u8_formats_and_subtitles(
            f'https://stream.mux.com/{playback_id}.m3u8',
            playback_id, 'mp4', query=filter_dict({'token': player['token'] or None}))
        info.update(id=playback_id, title=title or playback_id, formats=formats, subtitles=subtitles)
        if player['stream_type'] in ('live', 'll-live'):
            info['is_live'] = True
            info['live_status'] = 'is_live'
        elif kind == 'live_streams':
            info['live_status'] = 'was_live'
            info['was_live'] = True
        return info


class FourthwallCheckoutIE(FourthwallIE):
    """Logged-out catalog links use the post id shared by the episode routes."""

    _VALID_URL = (
        r'https?://(?P<host>[^/?#]+)/supporters/payments/checkout/'
        r'posts/(?P<id>\d+)'
    )
    IE_NAME = 'fourthwall:checkout'
    IE_DESC = 'Fourthwall membership checkout link'

    def _real_extract(self, url):
        match = self._match_valid_url(url)
        host = match.group('host')
        post_id = match.group('id')
        for kind in _EPISODE_KINDS:
            page = f'https://{host}/supporters/{kind}/{post_id}'
            webpage = self._download_webpage(
                page, post_id, fatal=False, note=f'Checking Fourthwall {kind}')
            if not webpage or not _is_video_page(webpage):
                continue
            return self._from_webpage(page, webpage, host, kind, post_id)
        raise ExtractorError(
            'No Fourthwall video page for this membership post', expected=True)


class FourthwallPlaylistIE(InfoExtractor):
    _VALID_URL = r'https?://(?P<host>[^/?#]+)/supporters/videos/?(?:[?#]|$)'
    IE_NAME = 'fourthwall:videos'
    IE_DESC = 'Fourthwall membership video catalog'

    def _real_extract(self, url):
        host = self._match_valid_url(url).group('host')
        webpage = self._download_webpage(url, host)
        entries = []
        for entry in _catalog_entries(webpage, host):
            entries.append(self.url_result(
                entry['url'], FourthwallIE.ie_key(), entry['id'], entry['title']))
        return self.playlist_result(entries, playlist_id=f'{host}/videos')
