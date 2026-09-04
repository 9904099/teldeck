#!/usr/bin/env python3
import pathlib
import struct
import zlib

ROOT = pathlib.Path(__file__).resolve().parent


def png(size: int) -> bytes:
    pixels = bytearray()
    for y in range(size):
        pixels.append(0)
        for x in range(size):
            margin = size // 10
            radius = size // 5
            inside = margin <= x < size - margin and margin <= y < size - margin
            if inside:
                dx = min(x - margin, size - margin - 1 - x)
                dy = min(y - margin, size - margin - 1 - y)
                if dx < radius and dy < radius:
                    inside = (dx - radius) ** 2 + (dy - radius) ** 2 <= radius ** 2
            r, g, b, a = (31, 111, 235, 255) if inside else (0, 0, 0, 0)
            shaft = abs(x - size // 2) <= size // 18 and size // 4 <= y <= size * 3 // 5
            arrow = size * 2 // 5 <= y <= size * 3 // 4 and abs(x - size // 2) <= (y - size * 2 // 5)
            line = size * 3 // 4 <= y <= size * 4 // 5 and size // 4 <= x <= size * 3 // 4
            if inside and (shaft or arrow or line):
                r, g, b, a = 255, 255, 255, 255
            pixels.extend((r, g, b, a))

    def chunk(kind: bytes, data: bytes) -> bytes:
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data) & 0xFFFFFFFF)

    return b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", size, size, 8, 6, 0, 0, 0)) + chunk(b"IDAT", zlib.compress(bytes(pixels), 9)) + chunk(b"IEND", b"")


for size, names in {
    64: [ROOT / "ICON.PNG", ROOT / "app/ui/images/icon_64.png"],
    256: [ROOT / "ICON_256.PNG", ROOT / "app/ui/images/icon_256.png"],
}.items():
    payload = png(size)
    for target in names:
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(payload)
        target.chmod(0o644)
