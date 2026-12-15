#!/usr/bin/env python3
"""Build self-contained release executables; Python is needed only to package.

Usage: GO=/path/to/go python3 scripts/build.py
No signing credentials or cloud uploads are used by this script.
"""
import hashlib
import os
from pathlib import Path
import subprocess
import re
import shutil
import sys
import tempfile
import zipfile

root = Path(__file__).resolve().parent.parent
if len(sys.argv) != 1:
    sys.exit("Set the release version in VERSION and run python3 scripts/build.py")
version = (root / "VERSION").read_text().strip()
version_pattern = r"[0-9]+[.][0-9]+[.][0-9]+(?:-[a-zA-Z0-9.-]+)?"
if not re.fullmatch(version_pattern, version):
    sys.exit("Invalid VERSION. Expected major.minor.patch with an optional prerelease suffix.")
go = os.environ.get("GO", "go")
target = root / "dist"
target.mkdir(exist_ok=True)
# Finish all six builds before replacing any previous packages.
with tempfile.TemporaryDirectory(dir=target) as staging:
    dist = Path(staging)
    checksums = []
    for system, platform in (("linux", "linux"), ("darwin", "macos"), ("windows", "windows")):
        for arch, cpu in (("amd64", "x64"), ("arm64", "arm64")):
            label = f"chorus-{version}-{platform}-{cpu}"
            folder = dist / label
            folder.mkdir(exist_ok=True)
            binary = folder / ("chorus.exe" if system == "windows" else "chorus")
            subprocess.run(
                # Symbols stay in: stripped Go binaries trip antivirus ML models
                # (Defender flagged 0.4.0 as Trojan:Win32/Bearfoos.B!ml).
                [go, "build", "-trimpath", "-o", str(binary), "."],
                cwd=root, env=dict(os.environ, CGO_ENABLED="0", GOOS=system, GOARCH=arch), check=True,
            )
            archive = dist / f"{label}.zip"
            with zipfile.ZipFile(archive, "w", zipfile.ZIP_DEFLATED) as z:
                # Set Unix modes explicitly: a Windows host has no execute bit to copy,
                # which would leave the macOS and Linux programs unrunnable after unzip.
                for source, mode in ((binary, 0o755), (root / "GUIDE.md", 0o644), (root / "README.md", 0o644)):
                    info = zipfile.ZipInfo.from_file(source, source.name)
                    info.external_attr = (0o100000 | mode) << 16
                    info.compress_type = zipfile.ZIP_DEFLATED
                    z.writestr(info, source.read_bytes())
            checksums.append(f"{hashlib.sha256(archive.read_bytes()).hexdigest()}  {archive.name}")
            print(archive.name, flush=True)
    (dist / "SHA256SUMS").write_text("\n".join(checksums) + "\n")

    current = {item.name for item in dist.iterdir() if item.name != "SHA256SUMS"}
    for item in dist.iterdir():
        if item.is_dir():
            folder = target / item.name
            folder.mkdir(exist_ok=True)
            for binary in item.iterdir():
                binary.replace(folder / binary.name)
        else:
            item.replace(target / item.name)

# Restrict cleanup to Chorus package names, including the old Go labels.
package = re.compile(
    rf"chorus-{version_pattern}-(?:linux|windows|macos|darwin)-(?:x64|amd64|arm64)(?:[.]zip)?"
)
for item in target.glob("chorus-*"):
    if item.name in current or not package.fullmatch(item.name) or item.is_symlink():
        continue
    if item.is_file() and item.suffix == ".zip":
        item.unlink()
    elif item.is_dir():
        # Unpacked folders hold only the executable this script put there.
        shutil.rmtree(item)
