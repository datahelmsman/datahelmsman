#!/usr/bin/env python3
"""Builds sprite.svg from catppuccin/vscode-icons (MIT, see LICENSE) and a few
own icons drawn in the same 16x16 stroke style. Needs network access.

    python3 -I build.py

Symbols are named l-<name> (Latte) and d-<name> (Macchiato); CSS shows the one
that matches the theme."""
import re
import urllib.request

BASE = "https://raw.githubusercontent.com/catppuccin/vscode-icons/main/icons/%s/%s.svg"
FLAVORS = {"l": "latte", "d": "macchiato"}

# own name -> catppuccin file name
FROM_CATPPUCCIN = {
    "db": "database", "folder": "_folder", "folder-open": "_folder_open", "schema": "folder_database",
    "doc": "json", "csv": "csv", "search": "search", "key": "key", "go": "go", "python": "python",
    "java": "java", "php": "php", "typescript": "typescript", "javascript": "javascript",
    "history": "log", "text": "text",
}

# palette per flavor: blue, mauve, teal, green, peach, text
PALETTE = {
    "l": dict(blue="#1e66f5", mauve="#8839ef", teal="#179299", green="#40a02b", peach="#fe640b", text="#4c4f69"),
    "d": dict(blue="#8aadf4", mauve="#c6a0f6", teal="#8bd5ca", green="#a6da95", peach="#f5a97f", text="#cad3f5"),
}

# name -> (colour, path data)
OWN = {
    "table": ("blue", "M2.5 3.5h11v9h-11zM2.5 6.5h11M2.5 9.5h11M6.5 6.5v6"),
    "view": ("mauve", "M1.5 8s2.3-4 6.5-4 6.5 4 6.5 4-2.3 4-6.5 4-6.5-4-6.5-4M8 6.2a1.8 1.8 0 1 0 0 3.6 1.8 1.8 0 0 0 0-3.6"),
    "documents": ("teal", "M4.5 2.5h7v9h-7zM2.5 4.5v9h7"),
    "console": ("green", "M2.5 3.5h11v9h-11zM5 6.5l2 1.5-2 1.5M8.5 10h2.5"),
    "diagram": ("peach", "M2.5 2.5h4v3h-4zM9.5 2.5h4v3h-4zM6 10.5h4v3H6zM4.5 5.5v2.5h7V5.5M8 8v2.5"),
    "pipeline": ("mauve", "M2.5 3h11M2.5 8h11M2.5 13h11M8 3.5v4M8 8.5v4"),
    "import": ("text", "M8 9V2M5.2 4.8L8 2l2.8 2.8M2.5 10v3.5h11V10"),
    "export": ("text", "M8 2v7M5.2 6.4L8 9.2l2.8-2.8M2.5 10v3.5h11V10"),
    "edit": ("text", "M2.5 13.5l.7-3L10.8 3a1.4 1.4 0 0 1 2 2L5.2 12.6zM9.6 4.2l2.2 2.2"),
    "plus": ("text", "M8 3v10M3 8h10"),
    "compare": ("text", "M2.5 5h9M9 2.5L11.5 5 9 7.5M13.5 11h-9M7 8.5L4.5 11 7 13.5"),
    "code": ("text", "M5.5 4L1.5 8l4 4M10.5 4l4 4-4 4"),
    "storage": ("peach", "M2.5 3.5h11v4h-11zM2.5 8.5h11v4h-11zM4.5 5.5h.01M4.5 10.5h.01"),
    "split": ("text", "M2.5 3.5h11v9h-11zM8 3.5v9"),
    "settings": ("text", "M2.5 4.5h11M2.5 8h11M2.5 11.5h11M5.5 3v3M10.5 6.5v3M7 10v3"),
}


def fetch(flavor, name):
    with urllib.request.urlopen(BASE % (flavor, name), timeout=30) as response:
        return response.read().decode()


def inner(svg):
    match = re.search(r"<svg[^>]*>(.*)</svg>", svg, re.S)
    return re.sub(r"\s+", " ", match.group(1)).strip()


out = ['<svg xmlns="http://www.w3.org/2000/svg" style="display:none">']
for key, flavor in FLAVORS.items():
    for name, source in FROM_CATPPUCCIN.items():
        out.append('<symbol id="%s-%s" viewBox="0 0 16 16">%s</symbol>' % (key, name, inner(fetch(flavor, source))))
    for name, (colour, path) in OWN.items():
        out.append(
            '<symbol id="%s-%s" viewBox="0 0 16 16"><path fill="none" stroke="%s" stroke-linecap="round" '
            'stroke-linejoin="round" d="%s"/></symbol>' % (key, name, PALETTE[key][colour], path))
out.append("</svg>")
with open("sprite.svg", "w") as handle:
    handle.write("\n".join(out) + "\n")
