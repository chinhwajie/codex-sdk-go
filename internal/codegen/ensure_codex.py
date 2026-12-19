"""Print the path to a working Codex CLI, bootstrapping it when missing."""

import argparse
import platform
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
from pathlib import Path, PurePosixPath
from urllib.request import urlopen


RELEASES = "https://github.com/openai/codex/releases/download"
OS_TARGETS = {
    "Linux": "unknown-linux-musl",
    "Darwin": "apple-darwin",
    "Windows": "pc-windows-msvc",
}
ARCH_TARGETS = {
    "x86_64": "x86_64",
    "amd64": "x86_64",
    "aarch64": "aarch64",
    "arm64": "aarch64",
}
VERSION_FILE = Path("schema/CODEX_VERSION")


def verify(binary):
    version = subprocess.check_output([binary, "--version"], text=True, timeout=15).strip()
    subprocess.run(
        [binary, "app-server", "generate-json-schema", "--help"],
        stdout=subprocess.DEVNULL, check=True, timeout=15,
    )
    return version


def install(destination, asset_name, url):
    print(f"Downloading {url}", file=sys.stderr)
    destination.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=destination.parent) as temp:
        candidate = Path(temp) / destination.name
        with urlopen(url, timeout=60) as response, tarfile.open(fileobj=response, mode="r|gz") as archive:
            for member in archive:
                if not member.isfile() or PurePosixPath(member.name).name not in (asset_name, destination.name):
                    continue
                with archive.extractfile(member) as source, candidate.open("wb") as output:
                    shutil.copyfileobj(source, output)
                break
            else:
                raise ValueError(f"no {asset_name} binary in release archive")
        candidate.chmod(0o755)
        version = verify(candidate)
        candidate.replace(destination)
    return version


def ensure(command, tools_dir):
    system = platform.system()
    machine = platform.machine()
    print(f"Checking Codex CLI for {system}/{machine}", file=sys.stderr)

    existing = shutil.which(command)
    if existing:
        binary = Path(existing).absolute()
        return binary, verify(binary)
    if command != "codex":
        raise ValueError(f"configured CODEX executable {command!r} was not found")

    os_target = OS_TARGETS.get(system)
    arch_target = ARCH_TARGETS.get(machine.lower())
    if not os_target or not arch_target:
        raise ValueError(f"no automatic Codex CLI install for {system}/{machine}; set CODEX to an installed executable")

    recorded = VERSION_FILE.read_text(encoding="utf-8").strip()
    match = re.fullmatch(r"codex-cli (\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)", recorded)
    if not match:
        raise ValueError(f"cannot read Codex CLI release version from {VERSION_FILE}")
    version = match.group(1)
    target = f"{arch_target}-{os_target}"
    suffix = ".exe" if system == "Windows" else ""
    binary = (tools_dir / version / target / f"codex{suffix}").absolute()
    if binary.is_file():
        return binary, verify(binary)

    asset = f"codex-{target}{suffix}"
    return binary, install(binary, asset, f"{RELEASES}/rust-v{version}/{asset}.tar.gz")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--codex", default="codex")
    parser.add_argument("--tools-dir", type=Path, default=Path(".tools/codex"))
    args = parser.parse_args()
    try:
        binary, version = ensure(args.codex, args.tools_dir)
    except (OSError, ValueError, subprocess.SubprocessError, tarfile.TarError) as error:
        parser.exit(1, f"could not prepare Codex CLI: {error}\n")
    print(f"Using {version} at {binary}", file=sys.stderr)
    print(binary)


if __name__ == "__main__":
    main()
