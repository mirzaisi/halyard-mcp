"""Local voice-message transcription for the WhatsApp archive.

Reads audio file paths (one per line) from stdin and writes, next to each
file, <file>.transcript.json with the text. Nothing leaves this computer:
faster-whisper runs locally (GPU if available, else CPU).

The daemon always passes --local-only: the model must already be on disk
(downloaded once by the owner during setup) and nothing is fetched at run
time. Without --local-only (manual setup use only) a missing model is
downloaded from Hugging Face into the user's cache.

Usage: python -I transcribe.py [--model large-v3-turbo] [--local-only]
Output lines: "ok <path>" or "err <path> <message>".
"""

import argparse
import json
import os
import sys
import time


def _make(name, local_only, **kw):
    from faster_whisper import WhisperModel

    try:  # use the cached model; no network
        return WhisperModel(name, local_files_only=True, **kw)
    except Exception:
        if local_only:
            raise RuntimeError(f"model {name} is not on disk; install it during setup")
        # manual setup run: download it once from Hugging Face
        return WhisperModel(name, local_files_only=False, **kw)


def load_model(name, local_only):
    try:
        import ctranslate2

        if ctranslate2.get_cuda_device_count() > 0:
            return _make(name, local_only, device="cuda", compute_type="float16"), "cuda"
    except Exception as e:  # CUDA libraries missing or broken: fall back to CPU
        print(f"warn cuda unavailable: {str(e)[:200]}", flush=True)
    return _make(name, local_only, device="cpu", compute_type="int8"), "cpu"


def write_atomic(path, data):
    tmp = path + ".partial"
    with open(tmp, "w", encoding="utf-8") as f:
        json.dump(data, f, ensure_ascii=False)
        f.flush()
        os.fsync(f.fileno())
    os.replace(tmp, path)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--model", default="large-v3-turbo")
    ap.add_argument("--local-only", action="store_true")
    args = ap.parse_args()

    files = [l.strip() for l in sys.stdin.read().splitlines() if l.strip()]
    if not files:
        return 0
    os.environ.setdefault("HF_HUB_DISABLE_TELEMETRY", "1")
    try:
        model, device = load_model(args.model, args.local_only)
    except Exception as e:
        print(f"fatal {str(e)[:300]}", flush=True)
        return 2
    print(f"model {args.model} on {device}", flush=True)
    for path in files:
        out = path + ".transcript.json"
        print(f"start {path}", flush=True)
        try:
            t0 = time.time()
            segments, info = model.transcribe(path, vad_filter=True, beam_size=5)
            text = " ".join(s.text.strip() for s in segments).strip()
            write_atomic(out, {
                "text": text,
                "language": info.language,
                "language_probability": round(info.language_probability, 3),
                "duration": round(info.duration, 1),
                "model": args.model,
                "device": device,
                "seconds": round(time.time() - t0, 1),
                "created_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
            })
            print(f"ok {path}", flush=True)
        except Exception as e:
            msg = str(e).replace("\n", " ")[:300]
            try:
                with open(path + ".transcript.err", "w", encoding="utf-8") as f:
                    f.write(msg)
            except OSError:
                pass
            print(f"err {path} {msg}", flush=True)
    return 0


if __name__ == "__main__":
    sys.exit(main())
