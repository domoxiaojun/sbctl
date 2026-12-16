#!/usr/bin/env python3
"""Rebuild the checked-in web-only subsets, not needed by the app or normal builds.

Use fonttools==4.61.1 and brotli==1.2.0. Supply an input directory with the
three upstream files named below. Keep both upstream OFLs in public/licenses.
"""
import hashlib
import sys
from pathlib import Path

from fontTools import subset
from fontTools.ttLib import TTFont

ROOT = Path(__file__).resolve().parents[1]
OUT = ROOT / "src/styles/fonts"
# lxgw/975Yuan@37b753f408b25d3ab3d25cbddb5dd9dacca0289a / TTF
# google/fonts@99c71a05dd6b9e1224bd42d3ecef52ad91f72f65 / ofl/nunito
FACES = (
    ("LXGW975YuanSC-400W.ttf", "d14f5a453a221525f0db4887412712cbc03a84d0dc44ce2d22d51d1c136ed9a1", "yuan-regular"),
    ("LXGW975YuanSC-500W.ttf", "f2ab724d799497b9eafed501528fbc15ba6987769b767ab450ee28f7b81bb4d8", "yuan-medium"),
    ("Nunito[wght].ttf", "bb55a5ca5c2042335b3991af27c4d0705d0ef41cac6164ac737fd8f2a1e85207", "nunito-latin"),
)


def ui_glyphs():
    # Only the shipped UI's fixed copy is an input. Never use live node or user data.
    # Calendar labels can also come from the locale, not from a TSX string.
    points = set(map(ord, "年月日时分秒周星期一二三四五六上午下午"))
    for p in [ROOT / "index.html", *(ROOT / "src").rglob("*")]:
        if p.suffix not in {".ts", ".tsx", ".css", ".html", ".json"} or "demo" in p.relative_to(ROOT).parts:
            continue
        points.update(ord(c) for c in p.read_text(encoding="utf-8") if "\u3400" <= c <= "\u9fff")
    return points


def rebuild(source):
    OUT.mkdir(exist_ok=True)
    fixed = ui_glyphs()
    for name, digest, dest in FACES:
        path = source / name
        if hashlib.sha256(path.read_bytes()).hexdigest() != digest:
            raise SystemExit(f"Unexpected font source: {name}")
        font = TTFont(path, recalcTimestamp=False)
        cmap = set(font.getBestCmap())
        if dest == "nunito-latin":
            chars = cmap & (set(range(0x20, 0x100)) | set(range(0x2000, 0x2070)) | {0x20AC, 0x2212})
        else:
            chars = fixed | (cmap & (set(range(0x3000, 0x3040)) | set(range(0xFF01, 0xFF61))))
            if fixed - cmap:
                raise SystemExit(f"Unsupported UI characters: {sorted(fixed - cmap)}")
        options = subset.Options()
        options.name_IDs = [0, 1, 2, 3, 4, 5, 6, 13, 14]
        sub = subset.Subsetter(options)
        sub.populate(unicodes=chars)
        sub.subset(font)
        font.flavor = "woff2"
        target = OUT / (dest + ".woff2")
        font.save(target)
        print(f"{dest}: {len(chars)} characters, {target.stat().st_size} bytes")


if __name__ == "__main__":
    rebuild(Path(sys.argv[1]))
