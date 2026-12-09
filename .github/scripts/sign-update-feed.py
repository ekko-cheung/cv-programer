"""Generate the signed update manifest used by both the Rust and Viva clients."""

import base64
import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile


def sign_feed(directory, tag, releases, public_text, private_text):
    if not re.fullmatch(r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)", tag):
        raise ValueError("Expected a stable release tag of the form vX.Y.Z")
    version = tag[1:]
    public = base64.b64decode(public_text.strip(), validate=True)
    private = base64.b64decode(private_text.strip(), validate=True)
    if len(public) != 32 or len(private) != 64 or private[32:] != public:
        raise ValueError("Update keys must be a matching Viva Ed25519 key pair")
    assets = []
    for os_name, arch, file_format, suffix in (
        ("darwin", "arm64", "zip", "darwin-arm64.zip"),
        ("darwin", "amd64", "zip", "darwin-amd64.zip"),
        ("windows", "amd64", "nsis", "windows-amd64-setup.exe"),
    ):
        path = directory / f"cv-programer-{version}-{suffix}"
        size = path.stat().st_size
        if not 0 < size <= 256 * 1024 * 1024:
            raise ValueError(f"Invalid update asset size for {path.name}")
        with path.open("rb") as file:
            digest = hashlib.file_digest(file, "sha256").hexdigest()
        assets.append(dict(os=os_name, arch=arch, format=file_format, size=size,
                           url=f"{releases}/download/{tag}/{path.name}", sha256=digest))
    feed = dict(schema=1, app="com.cvprogramer.app", channel="stable", latest=dict(
        version=version, date=datetime.datetime.now(datetime.timezone.utc).isoformat(),
        notes_url=f"{releases}/tag/{tag}", min_os={"darwin": "13.0"}, assets=assets,
    ))
    manifest = directory / "latest-cpui.json"
    manifest.write_text(json.dumps(feed, indent=2) + "\n", encoding="utf-8")

    with tempfile.TemporaryDirectory() as tmp:
        key = Path(tmp) / "private.der"
        pub = Path(tmp) / "public.der"
        signature = Path(tmp) / "signature.bin"
        key.write_bytes(bytes.fromhex("302e020100300506032b657004220420") + private[:32])
        pub.write_bytes(bytes.fromhex("302a300506032b6570032100") + public)
        subprocess.run(["openssl", "pkeyutl", "-sign", "-rawin", "-keyform", "DER",
                        "-inkey", key, "-in", manifest, "-out", signature], check=True)
        subprocess.run(["openssl", "pkeyutl", "-verify", "-pubin", "-rawin", "-keyform", "DER",
                        "-inkey", pub, "-in", manifest, "-sigfile", signature], check=True)
        (directory / "latest-cpui.json.sig").write_bytes(base64.b64encode(signature.read_bytes()) + b"\n")


if __name__ == "__main__":
    public = os.environ.get("UPDATE_PUBLIC_KEY", "")
    private = os.environ.get("VIVA_UPDATE_KEY", "")
    if public or private:
        sign_feed(Path(sys.argv[1]), os.environ["RELEASE_TAG"], os.environ["RELEASES_URL"],
                  public, private)
    else:
        print("::warning::Update signing is unconfigured. Installers will be published without a feed.")
