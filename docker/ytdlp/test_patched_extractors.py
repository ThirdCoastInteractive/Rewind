"""Offline smoke fixtures for the pinned and patched yt-dlp package."""

from yt_dlp.downloader import PROTOCOL_MAP
from yt_dlp.downloader.live_chat import chat_window
from yt_dlp.extractor.kick import KickBaseIE, KickIE, KickVODIE
from unittest.mock import patch
from yt_dlp import YoutubeDL


def main():
    extractor = object.__new__(KickBaseIE)
    track = extractor._live_chat_subtitles(
        video_id="broadcast-123",
        channel_id=42,
        start_timestamp=1_700_000_000,
        duration=90,
        is_live=True,
    )
    assert track == {
        "live_chat": [{
            "url": "https://kick.com/api/v2/channels/42/messages",
            "ext": "json",
            "protocol": "kick_live_chat",
            "video_id": "broadcast-123",
            "channel_id": "42",
            "start_timestamp": 1_700_000_000,
            "duration": 90,
            "is_live": True,
        }],
    }, track
    assert extractor._live_chat_subtitles("broadcast-123", 42, None, 90, True) is None
    assert extractor._live_chat_subtitles("broadcast-123", 42, 0, 90, True) is None
    assert extractor._live_chat_subtitles("broadcast-123", None, 1_700_000_000, 90, True) is None
    assert "kick_live_chat" in PROTOCOL_MAP
    assert "twitch_live_chat" in PROTOCOL_MAP

    assert chat_window({"start_timestamp": 1_700_000_000, "is_live": True}, now=1_700_000_100) == (
        1_700_000_000, 1_700_000_100)
    assert chat_window({"is_live": True}, now=1_700_000_100) is None

    # Exercise KickIE's response mapping without making any HTTP requests.
    response = {
        "playback_url": "https://media.example/live.m3u8",
        "livestream": {
            "slug": "broadcast-123",
            "session_title": "Fixture stream",
            "start_time": "2023-11-14T22:13:20Z",
            "created_at": "2023-11-14T22:13:20Z",
            "release_timestamp": 1_700_000_000,
            "channel_id": 42,
            "channel": {"id": 42},
            "is_mature": False,
        },
    }
    with patch.object(KickIE, "_call_api", return_value=response), \
            patch.object(KickIE, "_extract_m3u8_formats", return_value=[{"format_id": "fixture"}]), \
            patch.object(KickIE, "_live_video_id", return_value=None):
        info = object.__new__(KickIE)._real_extract("https://kick.com/fixture-channel")
    assert info["subtitles"]["live_chat"][0]["protocol"] == "kick_live_chat", info
    assert info["subtitles"]["live_chat"][0]["channel_id"] == "42", info
    assert info["subtitles"]["live_chat"][0]["start_timestamp"] == 1_700_000_000, info

    missing_start = {"playback_url": response["playback_url"], "livestream": {
        "slug": "broadcast-123", "session_title": "Fixture stream", "channel_id": 42,
        "channel": {"id": 42}, "is_mature": False,
    }}
    with patch.object(KickIE, "_call_api", return_value=missing_start), \
            patch.object(KickIE, "_extract_m3u8_formats", return_value=[{"format_id": "fixture"}]), \
            patch.object(KickIE, "_live_video_id", return_value=None):
        info = object.__new__(KickIE)._real_extract("https://kick.com/fixture-channel")
    assert "subtitles" not in info, info


def test_kick_modern_vod():
    video_id = "01a156b5-d6c0-780a-a3c9-5b76b6b4a6f1"
    url = f"https://kick.com/kinocasinogaming/videos/{video_id}"
    modern_data = {
        "id": video_id,
        "channel": {"id": 3150403, "slug": "kinocasinogaming", "username": "KinoCasinoGaming"},
        "duration": 27171,
        "end_time": "2026-10-20T08:01:29Z",
        "start_time": "2026-10-20T00:28:40Z",
        "is_live": False,
        "recording_url": "https://stream.kick.com/example/media/hls/master.m3u8",
        "title": "Fixture VOD",
        "thumbnail": {"src": "https://files.kick.com/video/fixture.jpg"},
    }

    def extract(data, legacy=None):
        channel_reply = {"id": 3150403}
        modern_reply = {"data": data, "message": "Success"}
        with patch.object(KickVODIE, "_call_api", side_effect=[channel_reply, *([legacy] if legacy else [])]) as call_api, \
                patch.object(KickVODIE, "_download_json", return_value=modern_reply) as download_json, \
                patch.object(KickVODIE, "_extract_m3u8_formats", return_value=[{"format_id": "fixture"}]), \
                patch.object(KickVODIE, "_playback", return_value=None):
            with YoutubeDL({"quiet": True, "skip_download": True}) as downloader:
                info = KickVODIE(downloader)._real_extract(url)
        return info, call_api, download_json

    info, call_api, download_json = extract(modern_data)
    assert KickVODIE.suitable(url)
    assert info["id"] == video_id and info["is_live"] is False, info
    assert info["duration"] == 27171, info
    assert call_api.call_count == 1 and call_api.call_args.args[0] == "v2/channels/kinocasinogaming"
    assert download_json.call_args.args[0] == f"https://web.kick.com/api/v1/channels/3150403/videos/{video_id}"

    # The current API reports an open DVR as live; preserve that explicit state.
    open_vod = {**modern_data, "is_live": True}
    info, _, _ = extract(open_vod)
    assert info["is_live"] is True, info

    # Missing state stays unknown even if the playback endpoint has no result.
    unknown_state = {key: value for key, value in modern_data.items() if key != "is_live"}
    info, _, _ = extract(unknown_state)
    assert "is_live" not in info, info

    legacy = {"source": "https://media.example/legacy.m3u8", "livestream": {"is_live": False}}
    wrong_id = {**modern_data, "id": "another-video"}
    info, call_api, _ = extract(wrong_id, legacy)
    assert info["id"] == video_id and info["is_live"] is False, info
    assert call_api.call_count == 2 and call_api.call_args.args[0] == f"v1/video/{video_id}"

    wrong_channel = {**modern_data, "channel": {**modern_data["channel"], "id": 999}}
    info, call_api, _ = extract(wrong_channel, legacy)
    assert info["id"] == video_id and info["is_live"] is False, info
    assert call_api.call_count == 2 and call_api.call_args.args[0] == f"v1/video/{video_id}"


def test_kick_finished_vod_keeps_recording_when_dvr_exists():
    video_id = "01a156b5-d6c0-780a-a3c9-5b76b6b4a6f1"
    url = f"https://kick.com/kinocasinogaming/videos/{video_id}"
    modern_data = {
        "id": video_id,
        "channel": {"id": 3150403, "slug": "kinocasinogaming"},
        "duration": 27171,
        "is_live": False,
        "recording_url": "https://stream.kick.com/example/media/hls/master.m3u8",
        "title": "Fixture VOD",
        "thumbnail": {"src": "https://files.kick.com/video/fixture.jpg"},
    }
    playback = {"playback_url": {
        "dvr": "https://stream.kick.com/dvr.m3u8",
        "live": "https://stream.kick.com/live.m3u8",
    }}

    def extract(data):
        with patch.object(KickVODIE, "_call_api", return_value={"id": 3150403}), \
                patch.object(KickVODIE, "_download_json", return_value={"data": data, "message": "Success"}), \
                patch.object(KickVODIE, "_extract_m3u8_formats", return_value=[{"format_id": "recording"}]), \
                patch.object(KickVODIE, "_hls_formats", return_value=[{"format_id": "dvr"}]) as hls, \
                patch.object(KickVODIE, "_playback", return_value=playback):
            with YoutubeDL({"quiet": True, "skip_download": True}) as downloader:
                return KickVODIE(downloader)._real_extract(url), hls

    info, hls = extract(modern_data)
    assert info["is_live"] is False, info
    assert info["formats"] == [{"format_id": "recording"}], info
    assert hls.call_count == 0

    open_vod = {**modern_data, "is_live": True}
    info, hls = extract(open_vod)
    assert info["is_live"] is True, info
    assert hls.call_count >= 1
    assert info["formats"][0]["format_id"] == "dvr", info

    unknown = {key: value for key, value in modern_data.items() if key != "is_live"}
    info, hls = extract(unknown)
    assert info["is_live"] is True, info
    assert hls.call_count >= 1

if __name__ == "__main__":
    main()
    test_kick_modern_vod()
    test_kick_finished_vod_keeps_recording_when_dvr_exists()
