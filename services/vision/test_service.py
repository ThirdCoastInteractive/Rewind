from io import BytesIO
import asyncio
import hashlib
import json
import numpy as np
import os
from pathlib import Path
from PIL import Image
import stat
from fastapi.testclient import TestClient
import pytest
import app
from inference import array_string
import inference
import models

client = TestClient(app.app)

def test_contract_and_missing_models():
    assert client.get('/ping').text == 'pong'
    assert client.post('/predict', data={'entries': '{}'}).status_code == 422
    response = client.post('/predict', data={'entries': json.dumps({'clip': {'textual': {'modelName': 'unknown'}}}), 'text': 'test'})
    assert response.status_code == 503
    assert 'waiting_model' in response.text
    assert client.post('/v1/runtime/release').json() == {'released': True}

def test_missing_face_runtime_dependency_fails_health_startup(monkeypatch):
    original = app.importlib.import_module

    def missing_face(module, package=None):
        if module == 'insightface':
            # Isolate failure of the nested import even on a CPU-only test host.
            return object()
        if module == 'insightface.model_zoo.scrfd':
            raise ModuleNotFoundError('insightface model_zoo.scrfd')
        return original(module, package)

    monkeypatch.setattr(app.importlib, 'import_module', missing_face)
    async def startup():
        async with app.lifespan(app.app):
            pass

    try:
        asyncio.run(startup())
        assert False, 'startup accepted missing face runtime dependency'
    except RuntimeError as exc:
        assert 'vision face runtime dependency unavailable' in str(exc)
        assert 'insightface model_zoo.scrfd' in str(exc)

def test_missing_required_face_model_fails_health_startup(monkeypatch):
    monkeypatch.setattr(app, "_validate_face_runtime", lambda: None)
    def missing_model(name, verify=False):
        assert name == 'antelopev2'
        assert verify is True
        raise models.ModelUnavailable('antelopev2 manifest missing', cause='model_missing')

    monkeypatch.setattr(app, 'installed', missing_model)
    async def startup():
        async with app.lifespan(app.app):
            pass

    try:
        asyncio.run(startup())
        assert False, 'startup accepted missing required face model'
    except RuntimeError as exc:
        assert 'vision required face model unavailable' in str(exc)
        assert 'antelopev2 manifest missing' in str(exc)

def test_vision_model_test_exercises_both_embeddings(monkeypatch):
    monkeypatch.setenv("VISION_TOKEN", "fixture")
    monkeypatch.setattr(app, "installed", lambda name, verify: {"fingerprint": "weights"})
    monkeypatch.setattr(inference.Engine, "session", lambda *args: None)
    calls = []
    monkeypatch.setattr(inference.Engine, "clip", lambda self, name, kind, payload: calls.append(kind))
    response = client.post("/v1/models/manage", headers={"Authorization": "Bearer fixture"},
                           json={"model": "ViT-B-32__openai", "action": "test"})
    assert response.status_code == 200
    assert calls == ["visual", "textual"]
    assert response.json() == {"inference": True, "fingerprint": "weights", "device": "cpu"}

def test_string_vectors():
    assert len(json.loads(array_string(np.ones(512)))) == 512
    for vector in [np.zeros(512), np.ones(511), np.full(512, np.nan)]:
        try:
            array_string(vector)
            assert False, 'accepted invalid vector'
        except ValueError:
            pass

def test_batch_ids(monkeypatch):
    monkeypatch.setattr(app.runtime, 'predict', lambda **kwargs: {'clip': '[1,2]'})
    raw = BytesIO()
    Image.new('RGB', (10, 20)).save(raw, format='JPEG')
    response = client.post('/v1/predict-batch', data={'entries': '{}', 'ids': '["a","b"]'}, files=[('images', ('a.jpg', raw.getvalue())), ('images', ('b.jpg', raw.getvalue()))])
    assert [r['id'] for r in response.json()['results']] == ['a', 'b']


def test_face_task_contract_and_model_recipe(monkeypatch):
    from models import MODELS
    assert MODELS["antelopev2"]["recipe"] == "scrfd640-arcface112-v1"
    assert "non-commercial research only" in MODELS["antelopev2"]["license"]
    monkeypatch.setattr(app.runtime, "predict", lambda **kwargs: {"facial-recognition": [], "imageWidth": 10, "imageHeight": 20})
    raw = BytesIO()
    Image.new('RGB', (10, 20)).save(raw, format='JPEG')
    response = client.post('/predict', data={
        'entries': json.dumps({'facial-recognition': {
            'detection': {'modelName': 'antelopev2', 'options': {'minScore': 0.7}},
            'recognition': {'modelName': 'antelopev2'},
        }}),
    }, files={'image': ('frame.jpg', raw.getvalue(), 'image/jpeg')})
    assert response.status_code == 200
    assert response.json()['facial-recognition'] == []

def test_face_install_requires_explicit_license_acceptance():
    try:
        models.install('antelopev2')
        assert False, 'installed face weights without license acceptance'
    except ValueError as exc:
        assert 'accept-insightface-license' in str(exc)

def test_install_publishes_runtime_readable_files(monkeypatch, tmp_path):
    class FakeResponse:
        def __init__(self):
            self.sent = False

        def __enter__(self):
            return self

        def __exit__(self, *args):
            return False

        def read(self, _size):
            if self.sent:
                return b''
            self.sent = True
            return b'model'

    monkeypatch.setattr(models, 'ROOT', tmp_path)
    monkeypatch.setattr(models.urllib.request, 'urlopen', lambda *args, **kwargs: FakeResponse())
    original_umask = os.umask(0o077)
    try:
        models.install('ViT-B-32__openai')
    finally:
        os.umask(original_umask)

    directory = tmp_path / 'ViT-B-32__openai'
    for relative in [*models.MODELS['ViT-B-32__openai']['files'], 'manifest.json']:
        mode = stat.S_IMODE((directory / relative).stat().st_mode)
        # Windows stat only reports the readonly bit, so 0644 is shown as 0666.
        if os.name == 'nt':
            assert mode & 0o444 == 0o444
        else:
            assert mode == 0o644
    if os.name != 'nt':
        for folder in (directory, directory / 'visual', directory / 'textual', tmp_path):
            assert stat.S_IMODE(folder.stat().st_mode) == 0o755


def _write_installed_model(root, name, payload=b'onnx'):
    spec = models.MODELS[name]
    directory = root / name
    files = {}
    for relative in spec['files']:
        path = directory / relative
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(payload)
        files[relative] = {'size': len(payload), 'sha256': hashlib.sha256(payload).hexdigest()}
    manifest = {
        'name': name,
        'revision': spec['revision'],
        'recipe': spec['recipe'],
        'license': spec['license'],
        'dimensions': 512,
        'files': files,
    }
    manifest['fingerprint'] = hashlib.sha256(json.dumps(manifest, sort_keys=True).encode()).hexdigest()
    (directory / 'manifest.json').write_text(json.dumps(manifest))
    return directory / 'detection' / 'model.onnx'


def test_unreadable_antelopev2_reports_path_uid_and_cause(monkeypatch, tmp_path):
    monkeypatch.setattr(models, 'ROOT', tmp_path)
    monkeypatch.setattr(models, 'VERIFIED', {})
    monkeypatch.setattr(models.os, 'getuid', lambda: 1000, raising=False)
    onnx = _write_installed_model(tmp_path, 'antelopev2')

    def deny(path, mode):
        text = str(path).replace('\\', '/')
        if text.endswith('detection/model.onnx'):
            return False
        return True

    monkeypatch.setattr(models.os, 'access', deny)
    try:
        models.installed('antelopev2')
        assert False, 'loaded an unreadable antelopev2 file'
    except models.ModelUnavailable as exc:
        text = str(exc).replace('\\', '/')
        assert exc.cause == 'model_unreadable'
        assert 'cause=model_unreadable' in text
        assert 'uid=1000' in text
        assert 'detection/model.onnx' in text
        assert str(onnx).replace('\\', '/') in text

    response = client.get('/v1/capabilities')
    face = next(row for row in response.json()['models'] if row['name'] == 'antelopev2')
    assert face['ready'] is False
    assert face['cause'] == 'model_unreadable'
    assert 'uid=1000' in face['error']
    assert 'detection/model.onnx' in face['error'].replace('\\', '/')


def test_subject_install_requires_explicit_license_acceptance(monkeypatch):
    spec = models.MODELS[models.SUBJECT_MODEL]
    assert spec['recipe'] == 'mediapipe-selfie-256-person-mask-v1'
    assert 'Apache-2.0' in spec['license']

    def fail_network(*args, **kwargs):
        raise AssertionError('subject install downloaded weights without an explicit license accept')

    monkeypatch.setattr(models.urllib.request, 'urlopen', fail_network)
    try:
        models.install(models.SUBJECT_MODEL)
        assert False, 'installed subject weights without license acceptance'
    except ValueError as exc:
        assert models.SUBJECT_MODEL in str(exc)
        assert 'accept-subject-license' in str(exc)


def test_missing_model_advertises_its_license_and_capability(monkeypatch):
    def missing(*args, **kwargs):
        raise models.ModelUnavailable("model missing")
    monkeypatch.setattr(app, "installed", missing)
    response = client.get("/v1/capabilities")
    subject = next(row for row in response.json()["models"] if row["name"] == models.SUBJECT_MODEL)
    assert subject["ready"] is False
    assert "Apache-2.0" in subject["license"]
    assert subject["capability"] == "Person cutouts for thumbnails"


def test_weight_urls_pin_subject_model_without_moving_immich():
    spec = models.MODELS[models.SUBJECT_MODEL]
    assert models._weight_url(models.SUBJECT_MODEL, spec, 'segmentation/model.onnx') == (
        'https://huggingface.co/onnx-community/mediapipe_selfie_segmentation/resolve/'
        '6d8b63c54c040422b7ec8adca7ec0776f32659db/onnx/model.onnx'
    )
    clip = models.MODELS['ViT-B-32__openai']
    assert models._weight_url('ViT-B-32__openai', clip, 'visual/model.onnx') == (
        'https://huggingface.co/immich-app/ViT-B-32__openai/resolve/'
        'a857c8de2c07bbcfa6646adfcf31b798845afa1e/visual/model.onnx'
    )


def _subject_frame():
    raw = BytesIO()
    Image.new('RGB', (10, 20)).save(raw, format='JPEG')
    return {
        'video_id': 'aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa',
        'timestamp': '12.5',
    }, {'image': ('frame.jpg', raw.getvalue(), 'image/jpeg')}


def test_uninstalled_subject_segmenter_reports_install_and_does_not_segment(monkeypatch):
    def missing(name, verify=False):
        raise models.ModelUnavailable(f'waiting_model: {name}: manifest missing', cause='model_missing')

    def no_session(self, name, component):
        raise AssertionError('uninstalled subject segmenter must not run')

    def no_face(self, name, image, min_score):
        raise AssertionError('subject mask must not fall back to a face ellipse')

    monkeypatch.setattr(inference, 'installed', missing)
    monkeypatch.setattr(inference.Engine, 'session', no_session)
    monkeypatch.setattr(inference.Engine, 'recognize', no_face)
    data, files = _subject_frame()
    response = client.post('/v1/subject-mask', data=data, files=files)
    assert response.status_code == 503
    assert not response.content.startswith(b'\x89PNG')
    body = response.json()['detail']
    assert body['model'] == models.SUBJECT_MODEL
    assert body['action'] == models.SUBJECT_INSTALL_ACTION
    assert 'accept-subject-license' in body['message']
    assert 'install' in body['action']
    assert 'ellipse' not in response.text
    assert 'boundingBox' not in response.text


def test_subject_mask_png_comes_from_the_segmenter(monkeypatch):
    class Spec:
        def __init__(self, name):
            self.name = name

    class FakeSession:
        def get_inputs(self):
            return [Spec('pixel_values')]

        def get_outputs(self):
            return [Spec('alphas')]

        def run(self, names, feeds):
            assert names == ['alphas']
            tensor = feeds['pixel_values']
            assert tensor.shape == (1, 3, 256, 256)
            assert tensor.dtype == np.float32
            plane = np.zeros((1, 1, 256, 256), np.float32)
            plane[:, :, 40:80, 30:90] = 1
            return [plane]

    def no_face(self, name, image, min_score):
        raise AssertionError('subject mask must not fall back to a face ellipse')

    monkeypatch.setattr(inference, 'installed', lambda name, verify=False: {'name': name})
    monkeypatch.setattr(inference.Engine, 'session', lambda self, name, component: FakeSession())
    monkeypatch.setattr(inference.Engine, 'recognize', no_face)
    data, files = _subject_frame()
    response = client.post('/v1/subject-mask', data=data, files=files)
    assert response.status_code == 200
    assert response.headers['content-type'].startswith('image/png')
    assert response.headers['x-vision-model'] == models.SUBJECT_MODEL
    assert response.headers['x-vision-video-id'] == data['video_id']
    assert response.headers['x-vision-timestamp'] == '12.5'
    assert response.headers['x-vision-mask-encoding'] == 'grayscale-png'
    mask = Image.open(BytesIO(response.content))
    assert mask.mode == 'L'
    assert mask.size == (10, 20)
    assert response.headers['x-vision-width'] == '10'
    assert response.headers['x-vision-height'] == '20'
    pixels = np.asarray(mask)
    assert int(pixels.min()) < 10
    assert int(pixels.max()) > 200


def test_ml_dockerfile_publishes_readable_vision_models():
    dockerfile = next((parent / 'ml.Dockerfile' for parent in Path(__file__).resolve().parents if (parent / 'ml.Dockerfile').is_file()), None)
    if dockerfile is None:
        pytest.skip('monorepo Dockerfile is not included in the service image')
    text = dockerfile.read_text()
    assert text.count('chmod -R a+rX /opt/vision /models/vision') == 3
