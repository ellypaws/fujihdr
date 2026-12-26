# /// script
# requires-python = ">=3.12,<3.13"
# dependencies = ["numpy==2.5.5", "opencv-python-headless==5.1.0.95", "onnxruntime-directml==1.24.4; sys_platform == 'win32'", "onnxruntime==1.24.4; sys_platform != 'win32'"]
# ///
"""Find animals and people in FujiHDR thumbnails on this computer."""
import argparse
import hashlib
import json
import os
import sys
from concurrent.futures import ThreadPoolExecutor
from http.client import HTTPConnection
from pathlib import Path
from urllib.parse import urlsplit
from urllib.request import urlopen

import cv2
import numpy as np
import onnxruntime as ort

MODEL = "https://huggingface.co/lansing/MegaDetector-V6-yolov10-c-ONNX/resolve/13995564f575ec2a56fe49cb406c9d8858303db5/mdv6-yolov10-c_fp32_uint8-nhwc_det_640.onnx"
SHA256 = "3f39360b62fcd2c8afad9c48d8925ac6f0fabb1a42f1b3a509804f4d8dc73588"
MODEL_SIZE = 9_349_711


def status(phase, **fields):
    print(json.dumps({"phase": phase, **fields}), flush=True)


def detector(folder):
    path = folder / "mdv6-c-640.onnx"
    if not path.exists() or path.stat().st_size != MODEL_SIZE or hashlib.sha256(path.read_bytes()).hexdigest() != SHA256:
        status("download")
        with urlopen(MODEL, timeout=60) as response:
            data = response.read(MODEL_SIZE + 1)
        if len(data) != MODEL_SIZE or hashlib.sha256(data).hexdigest() != SHA256:
            raise ValueError("The detector download could not be verified")
        tmp = path.with_suffix(".partial")
        try:
            tmp.write_bytes(data)
            tmp.replace(path)
        finally:
            tmp.unlink(missing_ok=True)
    options = ort.SessionOptions()
    options.enable_mem_pattern = False
    options.intra_op_num_threads = 2
    options.log_severity_level = 3
    providers = ["CPUExecutionProvider"]
    if "DmlExecutionProvider" in ort.get_available_providers():
        providers.insert(0, "DmlExecutionProvider")
    try:
        return ort.InferenceSession(str(path), options, providers=providers)
    except Exception:
        if len(providers) == 1:
            raise
        return ort.InferenceSession(str(path), options, providers=providers[1:])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--address", required=True)
    parser.add_argument("--run", required=True)
    parser.add_argument("--data", type=Path, required=True)
    args = parser.parse_args()
    address = urlsplit(args.address)

    def get(route):
        # HTTPConnection sends thumbnails over loopback without using a system proxy.
        conn = HTTPConnection(address.hostname, address.port, timeout=30)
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
            height, width = [max(1, round(size * ratio)) for size in image.shape[:2]]
            image = cv2.resize(image, (width, height))
            x, y = (640 - width) // 2, (640 - height) // 2
            frame = np.full((1, 640, 640, 3), 114, dtype=np.uint8)
            frame[0, y:y+height, x:x+width] = cv2.cvtColor(image, cv2.COLOR_BGR2RGB)
            return frame, round(float((image.max(axis=2) >= 253).mean()), 5)
        except (OSError, cv2.error):
            return None

    path = args.data / "subjects.json"
    try:
        index = json.loads(path.read_text()) if path.exists() else {}
    except (ValueError, UnicodeError):
        index = {}
    if not isinstance(index, dict):
        index = {}
    todo = json.load(sys.stdin)
    total = len(todo)
    cv2.setNumThreads(1)
    def paused():
        if json.loads(get(f"subjects/{args.run}")):
            return False
        status("paused", done=count, skipped=skipped, total=total)
        return True

    count = skipped = 0
    if paused():
        return
    session = detector(args.data)
    key = session.get_inputs()[0].name
    status("scan", total=total)
    with ThreadPoolExecutor(4) as pool:
        for start in range(0, total, 16):
            if paused():
                return
            batch = todo[start:start+16]
            before = count
            for asset, loaded in zip(batch, pool.map(thumbnail, batch)):
                if loaded is None:
                    skipped += 1
                    continue
                frame, clipped = loaded
                boxes = session.run(None, {key: frame})[0][0]
                index[asset["version"]] = {
                    "animal": bool(np.any((boxes[:, 5] == 0) & (boxes[:, 4] >= .30))),
                    "person": bool(np.any((boxes[:, 5] == 1) & (boxes[:, 4] >= .25))),
                    "clipped": clipped,
                }
                count += 1
            if count != before:
                tmp = path.with_suffix(".partial")
                try:
                    tmp.write_text(json.dumps(index, separators=(",", ":")), encoding="utf-8")
                    tmp.replace(path)
                finally:
                    tmp.unlink(missing_ok=True)
            status("scan", done=count, skipped=skipped, total=total)


if __name__ == "__main__":
    main()
