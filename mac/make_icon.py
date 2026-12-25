"""Packs PNGs named 128.png, 256.png, 512.png and 1024.png into icon.icns: make_icon.py DIR"""
import struct, sys
from pathlib import Path
d = Path(sys.argv[1])
body = b""
for kind, size in ((b"ic07", 128), (b"ic08", 256), (b"ic09", 512), (b"ic10", 1024)):
    png = (d / f"{size}.png").read_bytes()
    body += kind + struct.pack(">I", len(png) + 8) + png
Path(__file__).with_name("icon.icns").write_bytes(b"icns" + struct.pack(">I", len(body) + 8) + body)
