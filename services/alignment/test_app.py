import unittest,tempfile,sys,os,subprocess
from pathlib import Path
from unittest.mock import Mock, patch
import app
import json
import wave
import threading
import time


class InferenceQueueTests(unittest.TestCase):
    def test_fifo_per_lane_and_bounded_priority(self):
        gate = app._InferenceQueue()
        order = []
        threads = []
        def run(label):
            with gate.slot(label.startswith("p")):
                order.append(label)

        # Queue all waiters in known order while the model is occupied.
        with gate.slot(False):
            for label in ("b1", "b2", "p1", "p2", "p3", "p4", "p5"):
                threads.append(threading.Thread(target=run, args=(label,), daemon=True))
                threads[-1].start()
                deadline = time.monotonic() + 2
                while True:
                    with gate.condition:
                        if sum(map(len, gate.lanes.values())) == len(threads):
                            break
                    self.assertLess(time.monotonic(), deadline)
                    time.sleep(.001)
            self.assertEqual(order, [])
        for t in threads:
            t.join(2)
            self.assertFalse(t.is_alive())
        self.assertEqual(order, ["p1", "p2", "p3", "b1", "p4", "p5", "b2"])

    def test_error_releases_model(self):
        gate = app._InferenceQueue()
        with self.assertRaises(ValueError), gate.slot(True):
            raise ValueError()
        self.assertFalse(gate.busy)
        with gate.slot(False):
            self.assertTrue(gate.busy)
import threading
import time


class InferenceQueueTests(unittest.TestCase):
    def test_fifo_per_lane_and_bounded_priority(self):
        gate = app._InferenceQueue()
        order = []
        threads = []
        def run(label):
            with gate.slot(label.startswith("p")):
                order.append(label)

        # Queue all waiters in known order while the model is occupied.
        with gate.slot(False):
            for label in ("b1", "b2", "p1", "p2", "p3", "p4", "p5"):
                threads.append(threading.Thread(target=run, args=(label,), daemon=True))
                threads[-1].start()
                deadline = time.monotonic() + 2
                while True:
                    with gate.condition:
                        if sum(map(len, gate.lanes.values())) == len(threads):
                            break
                    self.assertLess(time.monotonic(), deadline)
                    time.sleep(.001)
            self.assertEqual(order, [])
        for t in threads:
            t.join(2)
            self.assertFalse(t.is_alive())
        self.assertEqual(order, ["p1", "p2", "p3", "b1", "p4", "p5", "b2"])

    def test_error_releases_model(self):
        gate = app._InferenceQueue()
        with self.assertRaises(ValueError), gate.slot(True):
            raise ValueError()
        self.assertFalse(gate.busy)
        with gate.slot(False):
            self.assertTrue(gate.busy)


class CachedExcerptTests(unittest.TestCase):
    def test_exact_range_and_stale_cache(self):
        with tempfile.TemporaryDirectory() as tmp:
            source = Path(tmp) / "source.mp4"
            source.write_bytes(b"source")
            side = Path(tmp) / ".rewind-audio-16k.json"
            side.write_text(json.dumps(dict(source_path=str(source), size=6, modtime=source.stat().st_mtime_ns)))
            audio = Path(tmp) / ".rewind-audio-16k.wav"
            with wave.open(str(audio), "wb") as out:
                out.setparams((1, 2, 16000, 0, "NONE", "not compressed"))
                out.writeframes(b"AB" * 16000 + b"CD" * 16000)
            self.assertEqual(app._cached_pcm(source, 2, .75, 1.25), b"AB" * 4000 + b"CD" * 4000)
            with patch.dict(os.environ, {"DOWNLOADS_DIR": tmp, "ALIGNMENT_SCRATCH_DIR": tmp}), \
                    patch.object(app, "_source_duration", return_value=2), \
                    patch.object(app.subprocess, "run", side_effect=AssertionError("unexpected decode")), \
                    patch.object(app, "align_payload", return_value={"state": "valid", "words": []}) as align:
                self.assertEqual(app._recover_pcm(source, 1.75, 11.75), b"CD" * 4000)
                app.align_source_payload(dict(audio_path=str(source), text="test", language="en",
                                              start=.75, end=1.25, context_pad=0))
                samples = align.call_args.kwargs["samples"]
                self.assertEqual(len(samples), 8000)
                self.assertEqual(samples[0], int.from_bytes(b"AB", "little") / 32768)
                self.assertEqual(samples[-1], int.from_bytes(b"CD", "little") / 32768)
            self.assertFalse(app._cached_pcm(source, 3, .75, 1.25))
            source.write_bytes(b"changed")
            self.assertFalse(app._cached_pcm(source, 2, .75, 1.25))
            side.write_bytes(b"invalid")
            self.assertFalse(app._cached_pcm(source, 2, .75, 1.25))


# These tests stub WhisperX. Avoid loading a GPU runtime into the unit test
# process or re-importing its native libraries when restoring sys.modules.
@patch.dict(sys.modules, {"torch": None})
class Tests(unittest.TestCase):
 def test_missing(self):self.assertEqual(app.align_payload({'audio_path':'/missing','text':'x','language':'en'})['state'],'unalignable')
 def test_missing_model(self):
  with tempfile.TemporaryDirectory() as d:
   p=Path(d)/'a.wav';p.write_bytes(b'x')
   class W:
    def load_align_model(self,**kw):raise FileNotFoundError('model')
   old=sys.modules.get('whisperx');sys.modules['whisperx']=W()
   try:self.assertEqual(app.align_payload({'audio_path':str(p),'text':'x','language':'en','end':1})['state'],'missing_model')
   finally:
    if old is None:del sys.modules['whisperx']
    else:sys.modules['whisperx']=old
 def test_missing_word_is_partial(self):
  with tempfile.TemporaryDirectory() as d:
   p=Path(d)/'a.wav';p.write_bytes(b'x')
   class W:
    def load_align_model(self,**kw):return object(),{}
    def load_audio(self,*a):return object()
    def align(self,*a,**kw):return {'segments':[{'words':[{'word':'hello','start':0.1,'end':0.3}]}]}
   old=sys.modules.get('whisperx');sys.modules['whisperx']=W()
   try:
    self.assertEqual(app.align_payload({'audio_path':str(p),'text':'hello world','language':'en','end':1})['state'],'partial_unalignable')
    self.assertNotIn('score', app.align_payload({'audio_path':str(p),'text':'hello world','language':'en','end':1})['words'][0])
   finally:
    if old is None:del sys.modules['whisperx']
    else:sys.modules['whisperx']=old
 def test_score_round_trip(self):
  with tempfile.TemporaryDirectory() as d:
   p=Path(d)/'a.wav';p.write_bytes(b'x')
   class W:
    def load_align_model(self,**kw):
     if kw.get('model_name') is not None:raise AssertionError('default model sentinel must not be passed to WhisperX')
     return object(),{}
    def load_audio(self,*a):return object()
    def align(self,*a,**kw):return {'segments':[{'words':[{'word':'hello','start':0.2,'end':0.5,'score':0.82}]}]}
   old=sys.modules.get('whisperx');sys.modules['whisperx']=W()
   try:
    got=app.align_payload({'audio_path':str(p),'text':'hello','language':'en','model':'default','start':0,'end':1})
    self.assertEqual(got['state'],'valid')
    self.assertEqual(got['words'][0]['score'],0.82)
    self.assertAlmostEqual(got['words'][0]['start'],0.2)
    self.assertAlmostEqual(got['words'][0]['end'],0.5)
   finally:
    if old is None:del sys.modules['whisperx']
    else:sys.modules['whisperx']=old
 def test_duration_cache_only_reuses_success_for_unchanged_recordings(self):
  with tempfile.TemporaryDirectory() as d:
   p=Path(d)/'video.mp4';p.write_bytes(b'video')
   results=[Mock(returncode=1),Mock(returncode=0,stdout='nan'),Mock(returncode=0,stdout='100'),Mock(returncode=0,stdout='101')]
   with patch.object(app.subprocess,'run',side_effect=results) as run:
    for _ in range(2):
     with self.assertRaises(ValueError):app._source_duration(p)
    self.assertEqual(app._source_duration(p),100)
    self.assertEqual(app._source_duration(p),100)
    p.write_bytes(b'video plus a segment')
    self.assertEqual(app._source_duration(p),101)
    self.assertEqual(run.call_count,4)
 def test_source_alignment_extracts_bounded_context_and_cleans_scratch(self):
  with tempfile.TemporaryDirectory() as d:
   root=Path(d); source=root/'source.mp4'; source.write_bytes(b'video')
   scratch=root/'scratch'
   calls=[]
   def run(args,**kwargs):
    calls.append(args)
    if args[0]=='ffprobe':return subprocess.CompletedProcess(args,0,stdout='20.0',stderr='')
    Path(args[-1]).write_bytes(b'wav')
    return subprocess.CompletedProcess(args,0,stdout='',stderr='')
   expected={'state':'valid','words':[{'text':'hello','start':8.9,'end':9.1}]}
   with patch.dict(os.environ,{'DOWNLOADS_DIR':d,'ALIGNMENT_SCRATCH_DIR':str(scratch)}), patch.object(app.subprocess,'run',side_effect=run), patch.object(app,'align_payload',return_value=expected) as align:
    got=app.align_source_payload({'audio_path':str(source),'text':'hello','language':'en','start':10,'end':12,'context_pad':1.25})
   self.assertEqual(got['state'],'valid')
   self.assertIn('-ss',calls[1]);self.assertEqual(calls[1][calls[1].index('-ss')+1],'8.750000')
   self.assertEqual(calls[1][calls[1].index('-t')+1],'4.500000')
   self.assertEqual(align.call_args.args[0]['start'],8.75)
   self.assertEqual(align.call_args.args[0]['end'],13.25)
   self.assertEqual(list(scratch.iterdir()),[])
 def test_reply_flushes_before_process_exits(self):
  import subprocess,threading
  proc=subprocess.Popen([sys.executable,str(Path(app.__file__))],stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True)
  proc.stdin.write('{"audio_path":"/missing","text":"x","language":"en"}\n')
  proc.stdin.flush()
  box={}
  def read():
   box['line']=proc.stdout.readline()
  t=threading.Thread(target=read)
  t.start();t.join(2)
  try:
   self.assertFalse(t.is_alive(),'reply was not flushed')
   self.assertIn('unalignable',box.get('line',''))
  finally:
   proc.stdin.close();proc.wait(timeout=2)
   proc.stdout.close();proc.stderr.close()
 def test_normalizes_bcp47_language_curly_apostrophe_and_edge_rounding(self):
  with tempfile.TemporaryDirectory() as d:
   p=Path(d)/'a.wav';p.write_bytes(b'x')
   seen_lang=[]
   class W:
    def load_align_model(self,**kw):
     seen_lang.append(kw.get('language_code'))
     return object(),{}
    def load_audio(self,*a):return object()
    def align(self,segs,*a,**kw):
     return {'segments':[{'words':[
      {'word':"don't",'start':-0.01,'end':0.22,'score':0.9},
      {'word':'fucking','start':0.20,'end':0.55,'score':0.95},
      {'word':'a','start':0.60,'end':0.60,'score':0.7},
      {'word':'lot','start':0.70,'end':1.02,'score':0.85},
     ]}]}
   old=sys.modules.get('whisperx');sys.modules['whisperx']=W()
   app._models.clear()
   try:
    got=app.align_payload({'audio_path':str(p),'text':'don\u2019t fucking a lot','language':'en-US','start':10.0,'end':11.0})
    self.assertEqual(got['state'],'valid')
    self.assertEqual(seen_lang,['en'])
    self.assertAlmostEqual(got['words'][0]['start'],10.0)
    self.assertAlmostEqual(got['words'][1]['start'],10.22)
    self.assertGreater(got['words'][2]['end'],got['words'][2]['start'])
    self.assertAlmostEqual(got['words'][3]['end'],11.0)
   finally:
    app._models.clear()
    if old is None:del sys.modules['whisperx']
    else:sys.modules['whisperx']=old
 def test_rejects_und_language(self):
  with tempfile.TemporaryDirectory() as d:
   p=Path(d)/'a.wav';p.write_bytes(b'x')
   got=app.align_payload({'audio_path':str(p),'text':'hello','language':'und','start':0,'end':1})
   self.assertEqual(got['state'],'unsupported_language')

class AlignmentFailureTests(unittest.TestCase):
    def test_only_unsupported_languages_are_permanent(self):
        with tempfile.TemporaryDirectory() as directory:
            audio = Path(directory) / "excerpt.wav"
            audio.write_bytes(b"wav")
            request = {"audio_path": str(audio), "text": "hello", "language": "en", "end": 1}
            for phase, reason, expected in [
                ("load_align_model", "No default align-model for language: zz", "unsupported_language"),
                ("load_align_model", "The chosen align_model could not be found", "missing_model"),
                ("align", "invalid tensor shape", "error"),
            ]:
                whisperx = Mock()
                whisperx.load_align_model.return_value = (object(), {})
                getattr(whisperx, phase).side_effect = ValueError(reason)
                with self.subTest(phase=phase, reason=reason), patch.dict(sys.modules, {"whisperx": whisperx, "torch": None}), patch.object(app, "_models", {}):
                    result = app.align_payload(request)
                    self.assertEqual(result["state"], expected)
                    self.assertEqual(result["words"], [])


if __name__=='__main__':unittest.main()
