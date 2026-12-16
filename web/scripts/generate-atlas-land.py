#!/usr/bin/env python3
"""Convert Natural Earth v5.1.2 1:110m land GeoJSON into a small offline point mask."""
import json
import sys
from pathlib import Path

features = json.loads(Path(sys.argv[1]).read_text())["features"]
polygons = []
for feature in features:
    geometry = feature["geometry"]
    rings = [geometry["coordinates"]] if geometry["type"] == "Polygon" else geometry["coordinates"]
    for poly in rings:
        xs, ys = zip(*poly[0])
        polygons.append((min(xs), max(xs), min(ys), max(ys), poly))

def inside(x, y, ring):
    hit = False
    for (ax, ay), (bx, by) in zip(ring, ring[1:]):
        if (ay > y) != (by > y) and x < (bx - ax) * (y - ay) / (by - ay) + ax:
            hit = not hit
    return hit

rows = []
for y in range(-86, 87, 2):
    line = [
        x for x in range(-179, 180, 2) if any(
            lo <= x <= hi and bottom <= y <= top and inside(x, y, poly[0])
            and not any(inside(x, y, hole) for hole in poly[1:])
            for lo, hi, bottom, top, poly in polygons
        )
    ]
    if line:
        rows.append([y, *line])

Path(sys.argv[2]).write_text("[\n" + ",\n".join(json.dumps(row, separators=(",", ":")) for row in rows) + "\n]\n")
