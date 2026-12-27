"""Regenerate the small bundled Potion table. Only maintainers need Python."""
import hashlib
from pathlib import Path
import struct
import sys
import urllib.request

BASE = "https://huggingface.co/minishlab/potion-base-2M/resolve/389b9f64be5aa4ae7a6bc6fe95ef20ce485ae5da/"
OUTPUT = Path(__file__).resolve().parents[1] / "internal/embedding"


def source(name, expected):
    if len(sys.argv) == 2:
        data = (Path(sys.argv[1]) / name).read_bytes()
    else:
        with urllib.request.urlopen(BASE + name) as response:
            data = response.read()
    if hashlib.sha256(data).hexdigest() != expected:
        raise ValueError(f"{name} checksum mismatch")
    return data


vocab = source("vocab.txt", "1394523a67ddd404a825428018c0582a6998bcfa044ecbcbf1f4d71adb94c61c")
model = source("model.safetensors", "f95ffde02ad06f63ae38eb9d400038cd5ccaf8411ec3cb650c6025113f96cbb8")
# This pinned checkpoint has one F32 tensor of shape [29528, 64].
offset = 8 + struct.unpack_from("<Q", model)[0]
table = bytearray()
for row in struct.iter_unpack("<64f", model[offset:]):
    scale = max(map(abs, row)) / 127 or 1
    table.extend(struct.pack("<f64b", scale, *(round(x / scale) for x in row)))
(OUTPUT / "vocab.txt").write_bytes(vocab)
(OUTPUT / "potion.bin").write_bytes(table)
