import numpy as np
import pytest
import soundfile as sf

import voice_embeddings as voice


class FakeEncoder:
    def __init__(self, **_kwargs):
        pass

    def embed_utterance(self, samples):
        # Deterministic, finite unit vector without loading a recognition model.
        return np.eye(256, dtype=np.float32)[0]


def _audio(tmp_path, seconds=24):
    path = tmp_path / "synthetic.wav"
    rate = voice.SAMPLE_RATE
    t = np.arange(rate * seconds, dtype=np.float32) / rate
    sf.write(path, (0.1 * np.sin(2 * np.pi * 220 * t)).astype(np.float32), rate)
    return str(path)


def test_embeddings_use_trimmed_nonoverlapping_segments(tmp_path, monkeypatch):
    monkeypatch.setattr(voice, "model_fingerprint", lambda: "test-fingerprint")
    turns = [
        {"start": 0.0, "end": 6.0, "speaker": "speaker_0"},
        {"start": 7.0, "end": 13.0, "speaker": "speaker_0"},
        {"start": 14.0, "end": 20.0, "speaker": "speaker_0"},
        # This overlap must be excluded from speaker_0.
        {"start": 4.0, "end": 5.0, "speaker": "speaker_1"},
    ]
    result = voice.build_voice_embeddings(_audio(tmp_path), "cpu", turns, FakeEncoder, lambda audio: audio)
    assert result["fingerprint"] == "test-fingerprint"
    assert len(result["embeddings"]) == 1
    embedding = result["embeddings"][0]
    assert embedding["speaker"] == "speaker_0"
    assert embedding["sample_count"] == 3
    assert embedding["speech_seconds"] >= 12
    assert len(embedding["vector"]) == 256
    assert np.linalg.norm(embedding["vector"]) == pytest.approx(1.0)


def test_insufficient_speech_is_skipped(tmp_path, monkeypatch):
    monkeypatch.setattr(voice, "model_fingerprint", lambda: "test-fingerprint")
    turns = [{"start": 0.0, "end": 8.0, "speaker": "speaker_0"}]
    result = voice.build_voice_embeddings(_audio(tmp_path), "cpu", turns, FakeEncoder, lambda audio: audio)
    assert result["embeddings"] == []


def test_short_solo_turns_accumulate_without_using_crosstalk(tmp_path, monkeypatch):
    monkeypatch.setattr(voice, "model_fingerprint", lambda: "test-fingerprint")
    turns = [
        {"start": index * 3.0, "end": index * 3.0 + 2.8, "speaker": "speaker_0"}
        for index in range(9)
    ]
    turns.append({"start": 0.0, "end": 3.0, "speaker": "speaker_1"})
    clean = voice._clean_intervals(turns, 30.0)
    assert all(start >= 3.0 for start, _ in clean["speaker_0"])
    assert all(end - start < voice.MIN_SEGMENT_SECONDS for start, end in clean["speaker_0"])
    result = voice.build_voice_embeddings(_audio(tmp_path, seconds=30), "cpu", turns, FakeEncoder, lambda audio: audio)
    assert [embedding["speaker"] for embedding in result["embeddings"]] == ["speaker_0"]
    assert result["embeddings"][0]["sample_count"] == 4
    assert result["embeddings"][0]["speech_seconds"] == pytest.approx(20, abs=0.02)


def test_reference_can_keep_thirty_seconds_after_vad(tmp_path, monkeypatch):
    monkeypatch.setattr(voice, "model_fingerprint", lambda: "test-fingerprint")
    path = _audio(tmp_path, seconds=55)
    turns = [{"start": 0.0, "end": 55.0, "speaker": "speaker_0"}]
    remove_silence = lambda audio: audio[: int(audio.size * 0.8)]
    target = voice.build_voice_embeddings(path, "cpu", turns, FakeEncoder, remove_silence)
    reference = voice.build_voice_embeddings(path, "cpu", turns, FakeEncoder, remove_silence, reference=True)
    assert target["embeddings"][0]["speech_seconds"] < 30
    assert reference["embeddings"][0]["speech_seconds"] >= 30
    assert reference["embeddings"][0]["sample_count"] > voice.MAX_SAMPLES


def test_duplicate_same_speaker_turns_do_not_inflate_samples_or_speech(tmp_path, monkeypatch):
    monkeypatch.setattr(voice, "model_fingerprint", lambda: "test-fingerprint")
    path = _audio(tmp_path)
    turn = {"start": 0.0, "end": 20.0, "speaker": "speaker_0"}
    preprocess = lambda audio: audio

    single = voice.build_voice_embeddings(path, "cpu", [turn], FakeEncoder, preprocess)["embeddings"][0]
    duplicated = voice.build_voice_embeddings(path, "cpu", [turn, turn, turn], FakeEncoder, preprocess)["embeddings"][0]

    assert duplicated["sample_count"] == single["sample_count"] == 3
    assert duplicated["speech_seconds"] == single["speech_seconds"]


def test_long_continuous_speech_is_capped_at_five_samples_and_30_seconds(tmp_path, monkeypatch):
    monkeypatch.setattr(voice, "model_fingerprint", lambda: "test-fingerprint")
    turns = [{"start": 0.0, "end": 60.0, "speaker": "speaker_0"}]
    result = voice.build_voice_embeddings(
        _audio(tmp_path, seconds=60), "cpu", turns, FakeEncoder, lambda audio: audio
    )

    embedding = result["embeddings"][0]
    assert embedding["sample_count"] == 5
    assert embedding["speech_seconds"] <= 30.0


def test_vad_speech_below_segment_minimum_is_skipped(tmp_path, monkeypatch):
    monkeypatch.setattr(voice, "model_fingerprint", lambda: "test-fingerprint")
    turns = [{"start": 0.0, "end": 20.0, "speaker": "speaker_0"}]
    little_speech = lambda audio: audio[: int(2.5 * voice.SAMPLE_RATE)]
    result = voice.build_voice_embeddings(_audio(tmp_path), "cpu", turns, FakeEncoder, little_speech)

    assert result["embeddings"] == []


def test_contaminated_segments_below_consistency_minimum_are_skipped(tmp_path, monkeypatch):
    monkeypatch.setattr(voice, "model_fingerprint", lambda: "test-fingerprint")

    class ContaminatedEncoder(FakeEncoder):
        calls = 0

        def embed_utterance(self, samples):
            self.calls += 1
            vector = np.zeros(256, dtype=np.float32)
            vector[0 if self.calls < 3 else 1] = 1.0
            return vector

    turns = [{"start": 0.0, "end": 19.0, "speaker": "speaker_0"}]
    result = voice.build_voice_embeddings(
        _audio(tmp_path), "cpu", turns, ContaminatedEncoder, lambda audio: audio
    )

    assert result["embeddings"] == []


def test_nonfinite_turn_is_rejected(tmp_path):
    turns = [{"start": 0.0, "end": float("nan"), "speaker": "speaker_0"}]
    try:
        voice.build_voice_embeddings(_audio(tmp_path), "cpu", turns, FakeEncoder, lambda audio: audio)
    except voice.VoiceEmbeddingError:
        return
    raise AssertionError("expected invalid turn rejection")


def test_coherent_majority_survives_two_contaminated_samples(tmp_path, monkeypatch):
    monkeypatch.setattr(voice, "model_fingerprint", lambda: "test-fingerprint")

    class MixedEncoder(FakeEncoder):
        calls = 0

        def embed_utterance(self, samples):
            self.calls += 1
            vector = np.zeros(256, dtype=np.float32)
            vector[:2] = [1.0, 0.0] if self.calls <= 3 else [-0.8, 0.6]
            return vector

    result = voice.build_voice_embeddings(
        _audio(tmp_path, seconds=40), "cpu",
        [{"start": 0.0, "end": 40.0, "speaker": "speaker_0"}],
        MixedEncoder, lambda audio: audio,
    )
    embedding = result["embeddings"][0]
    assert embedding["sample_count"] == 3
    assert embedding["speech_seconds"] == pytest.approx(18)
    assert embedding["vector"][0] == pytest.approx(1)


def test_distributed_sampling_reaches_late_speech_without_duplicate_samples():
    segments = [(float(i * 10), float(i * 10 + 6)) for i in range(20)]
    groups = list(voice._distributed_groups(segments, 5))
    assert groups[0] == [segments[0]]
    assert groups[4] == [segments[-1]]
    assert len(groups) == len(segments)
    assert len({tuple(group) for group in groups}) == len(segments)


def test_long_tracks_compare_disjoint_sets_at_model_level(tmp_path, monkeypatch):
    monkeypatch.setattr(voice, "model_fingerprint", lambda: "test")
    calls = []

    class SplitEncoder(FakeEncoder):
        def embed_utterance(self, samples):
            calls.append(float(np.sqrt(np.mean(samples ** 2))))
            v = np.zeros(256)
            v[0], v[1] = 1, .1 * (-1) ** len(calls)
            return v

    result = voice.build_voice_embeddings(
        _audio(tmp_path, seconds=120), "cpu",
        [{"start": 0, "end": 120, "speaker": "speaker_0"}], SplitEncoder, lambda x: x,
    )
    item, = result["embeddings"]
    assert len(calls) == item["sample_count"] == 12
    assert calls == pytest.approx([.05] * 12)
    left, right = item["checks"]
    assert left[1] < 0 < right[1]
    assert item["vector"][1] == pytest.approx(0)


def test_long_tracks_abstain_on_split_and_duration_conflict():
    a, b = [1., 0.], [0., 1.]
    assert voice._long_consensus([a] * 6 + [b] * 6, [5] * 12) == []
    assert voice._long_consensus([a] * 7 + [b] * 5, [3] * 7 + [6] * 5) == []
    assert voice._long_consensus([a] * 10 + [b] * 2, [5] * 12) == list(range(10))


def test_hour_of_solo_speech_expands_coverage_without_full_decode(tmp_path, monkeypatch):
    monkeypatch.setattr(voice, "model_fingerprint", lambda: "test")
    monkeypatch.setattr(voice, "_clean_intervals", lambda *_: {
        "speaker_0": [(i * 10, i * 10 + 6) for i in range(600)]
    })
    starts = []

    def sample(_, group, limit):
        starts.append(group[0][0])
        return np.ones(voice.SAMPLE_RATE * 5, dtype=np.float32)

    monkeypatch.setattr(voice, "_read_sample", sample)
    result = voice.build_voice_embeddings(_audio(tmp_path), "cpu", [], FakeEncoder, lambda x: x)
    item, = result["embeddings"]
    assert item["sample_count"] == len(set(starts)) == 36
    assert (min(starts), max(starts)) == (0, 5990)
    assert len(item["checks"]) == 2


@pytest.mark.parametrize("speaker", ["speaker_0", "speaker_7", "speaker_8", "speaker_19"])
def test_embeddings_accept_every_supported_speaker_range(tmp_path, monkeypatch, speaker):
    monkeypatch.setattr(voice, "model_fingerprint", lambda: "test-fingerprint")
    turns = [{"start": 0.0, "end": 20.0, "speaker": speaker}]
    result = voice.build_voice_embeddings(_audio(tmp_path), "cpu", turns, FakeEncoder, lambda audio: audio)
    assert len(result["embeddings"]) == 1
    assert result["embeddings"][0]["speaker"] == speaker
    assert result["embeddings"][0]["sample_count"] == 3


def test_clean_intervals_accepts_full_twenty_speaker_diarization():
    turns = [{"start": index * 20.0, "end": index * 20.0 + 19.0, "speaker": f"speaker_{index}"} for index in range(20)]
    assert set(voice._clean_intervals(turns, 400.0)) == {f"speaker_{index}" for index in range(20)}


@pytest.mark.parametrize("speaker", ["speaker_-1", "speaker_20", "speaker_01", "speaker_١", "speaker_1x", "SPEAKER_1", "speaker_", "speaker_9999999999999999"])
def test_invalid_or_out_of_range_speaker_labels_remain_rejected(speaker):
    with pytest.raises(voice.VoiceEmbeddingError, match="speaker is outside speaker_0..speaker_19"):
        voice._clean_intervals([{"start": 0.0, "end": 20.0, "speaker": speaker}], 24.0)


def test_mixed_sample_cannot_bridge_two_unrelated_voices():
    a, b, mixture = [1, 0], [.28, .96], [.8, .6]
    for samples in ([a, a, mixture, b, b], [mixture, b, a, b, a]):
        assert voice._consistent_samples(samples, [5] * 5, 5, 12) == []


def test_short_interruptions_cannot_outvote_most_speech():
    samples = [[1, 0]] * 3 + [[0, 1]] * 2
    assert voice._consistent_samples(samples, [4, 4, 4, 6, 6], 5, 12) == []
    assert voice._consistent_samples(samples, [5, 5, 5, 6, 6], 5, 12) == [0, 1, 2]


def test_reserves_recover_clear_speech_without_exceeding_cap(tmp_path, monkeypatch):
    monkeypatch.setattr(voice, "model_fingerprint", lambda: "test-fingerprint")
    vectors = np.eye(voice.EMBEDDING_DIM)[[0, 1, 0, 2, 3, 0, 0, 0]]
    calls = []

    class MixedEncoder(FakeEncoder):
        def embed_utterance(self, samples):
            calls.append(len(samples))
            return vectors[len(calls) - 1]

    result = voice.build_voice_embeddings(
        _audio(tmp_path, seconds=60), "cpu",
        [{"start": 0.0, "end": 60.0, "speaker": "speaker_0"}],
        MixedEncoder, lambda audio: audio,
    )
    assert len(calls) == voice.MAX_SAMPLES + voice.RESERVE_SAMPLES
    sample = result["embeddings"][0]
    assert sample["sample_count"] == voice.MAX_SAMPLES
    assert sample["speech_seconds"] <= voice.MAX_SPEECH_SECONDS
    assert sample["vector"][0] == pytest.approx(1)


def test_pooled_turn_masks_speech_without_naming_any_of_its_members():
    turns = [{"start": 0, "end": 10, "speaker": "speaker_0"},
             {"start": 3, "end": 6, "speaker": "speaker_1", "pooled": True},
             {"start": 10, "end": 40, "speaker": "speaker_1"}]
    intervals = voice._clean_intervals(turns, 40)
    assert set(intervals) == {"speaker_0"}
    assert intervals["speaker_0"] == [(.15, 2.85), (6.15, 9.85)]
