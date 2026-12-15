#!/usr/bin/env python3
"""Build self-contained release executables; Python is needed only to package.

Usage: GO=/path/to/go python3 scripts/build.py [VERSION]
No signing credentials or cloud uploads are used by this script.
"""
import hashlib
import os
from pathlib import Path
import subprocess
import sys
import zipfile

root = Path(__file__).resolve().parent.parent
version = sys.argv[1] if len(sys.argv) > 1 else "0.2.1"
go = os.environ.get("GO", "go")
dist = root / "dist"
dist.mkdir(exist_ok=True)
checksums = []
for system, platform in (("linux", "linux"), ("darwin", "macos"), ("windows", "windows")):
    for arch, cpu in (("amd64", "x64"), ("arm64", "arm64")):
        label = f"chorus-{version}-{platform}-{cpu}"
        folder = dist / label
        folder.mkdir(exist_ok=True)
        binary = folder / ("chorus.exe" if system == "windows" else "chorus")
        subprocess.run(
            [go, "build", "-trimpath", "-ldflags", f"-s -w -X main.version={version}", "-o", str(binary), "."],
            cwd=root, env=dict(os.environ, CGO_ENABLED="0", GOOS=system, GOARCH=arch), check=True,
        )
        archive = dist / f"{label}.zip"
        with zipfile.ZipFile(archive, "w", zipfile.ZIP_DEFLATED) as z:
            z.write(binary, binary.name)
            z.write(root / "GUIDE.md", "GUIDE.md")
            z.write(root / "README.md", "README.md")
        with zipfile.ZipFile(archive) as z:
            for doc in ("README.md", "GUIDE.md"):
                if z.read(doc) != (root / doc).read_bytes():
                    raise ValueError(f"{archive.name} contains outdated {doc}")
        checksums.append(f"{hashlib.sha256(archive.read_bytes()).hexdigest()}  {archive.name}")
        print(archive.name, flush=True)
(dist / "SHA256SUMS").write_text("\n".join(checksums) + "\n")
