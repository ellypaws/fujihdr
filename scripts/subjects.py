# /// script
# requires-python = ">=3.12,<3.14"
# dependencies = ["numpy==2.5.5", "opencv-python-headless==5.1.0.95", "onnxruntime-directml==1.24.4; sys_platform == 'win32'", "onnxruntime>=1.24,<2; sys_platform != 'win32'"]
# ///
"""Index FujiHDR thumbnails locally on the host. Run with uv run scripts/subjects.py."""
import argparse
import hashlib
import json
import os
import sys
from concurrent.futures import ThreadPoolExecutor
from http.client import HTTPConnection
from pathlib import Path
from urllib.request import urlopen

import cv2
import numpy as np
import onnxruntime as ort

MODEL = "https://huggingface.co/lansing/MegaDetector-V6-yolov10-c-ONNX/resolve/main/mdv6-yolov10-c_fp32_uint8-nhwc_det_640.onnx"
SHA256 = "3f39360b62fcd2c8afad9c48d8925ac6f0fabb1a42f1b3a509804f4d8dc73588"


def detector(folder):
    path = folder / "mdv6-c-640.onnx"
    if not path.exists():
        print("Downloading MegaDetector v6 compact")
        with urlopen(MODEL, timeout=90) as response:
            data = response.read()
        if hashlib.sha256(data).hexdigest() != SHA256:
            raise ValueError("Unexpected model download")
        path.write_bytes(data)
    if hashlib.sha256(path.read_bytes()).hexdigest() != SHA256:
        raise ValueError(f"Unexpected model contents at {path}")
    options = ort.SessionOptions()
    options.enable_mem_pattern = False
    options.intra_op_num_threads = 2
    options.log_severity_level = 3
    return ort.InferenceSession(str(path), options, providers=[p for p in ("DmlExecutionProvider", "CPUExecutionProvider") if p in ort.get_available_providers()])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", type=int, default=32117)
    if sys.platform == "win32":
        cache = Path(os.environ["LOCALAPPDATA"])
    elif sys.platform == "darwin":
        cache = Path.home() / "Library" / "Caches"
    else:
        cache = Path(os.environ.get("XDG_CACHE_HOME") or Path.home() / ".cache")
    parser.add_argument("--data", type=Path, default=cache / "FujiHDR")
    parser.add_argument("--ipv6", action="store_true")
    args = parser.parse_args()

    def get(route):
        # Keep camera data on loopback even when the system has an HTTP proxy.
        conn = HTTPConnection("::1" if args.ipv6 else "127.0.0.1", args.port, timeout=90)
        try:
            conn.request("GET", "/api/v1/" + route)
            response = conn.getresponse()
            if response.status != 200:
                raise OSError(f"FujiHDR returned HTTP {response.status}")
            return response.read()
        finally:
            conn.close()

    def thumbnail(asset):
        try:
            data = get(f"assets/{asset['id']}/thumb")
            image = cv2.imdecode(np.frombuffer(data, np.uint8), cv2.IMREAD_COLOR)
            if image is None:
                return None
            ratio = 640 / max(image.shape[:2])
            image = cv2.resize(image, None, fx=ratio, fy=ratio)
            height, width = image.shape[:2]
            x, y = (640 - width) // 2, (640 - height) // 2
            frame = np.full((1, 640, 640, 3), 114, dtype=np.uint8)
            frame[0, y:y+height, x:x+width] = cv2.cvtColor(image, cv2.COLOR_BGR2RGB)
            return frame, round(float((image.max(axis=2) >= 253).mean()), 5)
        except (OSError, cv2.error) as error:
            print(asset["name"], error)
            return None

    if not args.data.is_dir():
        parser.error("Start FujiHDR first and use the same data directory.")
    path = args.data / "subjects.json"
    index = json.loads(path.read_text()) if path.exists() else {}
    assets = json.loads(get("snapshot"))["assets"]
    todo = [a for a in assets if not a.get("video") and a["version"] not in index]
    if not todo:
        print("No new photos to index.")
        return
    cv2.setNumThreads(1)
    session = detector(args.data)
    key = session.get_inputs()[0].name
    count = 0
    with ThreadPoolExecutor(4) as pool:
        for start in range(0, len(todo), 128):
            batch = todo[start:start+128]
            for asset, loaded in zip(batch, pool.map(thumbnail, batch)):
                if loaded is None:
                    continue
                frame, clipped = loaded
                boxes = session.run(None, {key: frame})[0][0]
                index[asset["version"]] = {
                    "animal": bool(np.any((boxes[:, 5] == 0) & (boxes[:, 4] >= .30))),
                    "person": bool(np.any((boxes[:, 5] == 1) & (boxes[:, 4] >= .25))),
                    "clipped": clipped,
                }
                count += 1
            tmp = path.with_suffix(".tmp")
            tmp.write_text(json.dumps(index, separators=(",", ":")))
            tmp.replace(path)
            print(f"Indexed {count} of {len(todo)}")
    if count < len(todo):
        raise SystemExit("Some thumbnails were unavailable. Run again to retry them.")


if __name__ == "__main__":
    main()
