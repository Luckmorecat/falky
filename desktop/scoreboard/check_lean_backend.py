"""Check the locked renderer dependencies for a standalone lean release."""

import argparse
from pathlib import Path
import subprocess


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--target", help="Cargo target triple (defaults to the host)")
    args = parser.parse_args()
    command = [
        "cargo", "+stable", "tree", "--locked", "-p", "falky-desktop-lean",
        "--edges", "normal,build", "--prefix", "none", "--color", "never",
        "--format", "{p}|{f}",
    ]
    if args.target:
        command.extend(["--target", args.target])
    tree = subprocess.check_output(command, cwd=Path(__file__).resolve().parents[1], text=True)
    packages = {}
    for line in tree.splitlines():
        package, features = line.removesuffix(" (*)").split("|", 1)
        name = package.split()[0]
        packages.setdefault(name, set()).update(filter(None, features.split(",")))

    forbidden = {"wgpu", "iced_wgpu", "naga", "ash", "metal", "d3d12"}
    found = sorted(name for name in packages if name in forbidden or name.startswith("wgpu-"))
    if found:
        raise SystemExit(f"GPU renderer dependencies in lean client: {', '.join(found)}")
    for name in ("iced", "iced_widget"):
        features = packages[name] & {"canvas", "qr_code", "wgpu", "wgpu-bare"}
        if features:
            raise SystemExit(f"Unexpected {name} features: {', '.join(sorted(features))}")
    if "tiny-skia" not in packages["iced_renderer"] or "iced_tiny_skia" not in packages:
        raise SystemExit("The lean client must use the tiny-skia compositor")
    if not {"glutin", "glow"}.issubset(packages):
        raise SystemExit("The lean share viewer must include its OpenGL backend")
    print("Lean UI uses tiny-skia with an on-demand OpenGL share viewer")


if __name__ == "__main__":
    main()
