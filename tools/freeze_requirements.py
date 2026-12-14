#!/usr/bin/env python3
"""Write the pinned and hashed Python requirements of the image.

Usage, against a built image (`make requirements` does the same):

    docker run --rm --entrypoint pip hivestrike:dev freeze | python3 tools/freeze_requirements.py

Every line of the freeze becomes an exact pin, followed by the SHA256 of every
file the package index holds for that release. Listing all files of a release
is what lets one requirements file serve linux/arm64 and linux/amd64 under
pip's --require-hashes. The build then installs exactly these versions, and
its rehearsal is the test of the set.
"""
import http.client
import json
import sys
import time
import urllib.error
import urllib.request

INDEX = "https://pypi.org/pypi"

HEADER = (
    "# Python packages of the image: every version pinned, every file hashed.\n"
    "# The Dockerfile installs this file with --require-hashes.\n"
    "#\n"
    "# To move to newer versions, install the newer set in a container and read\n"
    "# it back with `make requirements`, or raise a version here by hand and take\n"
    "# its hashes from https://pypi.org/pypi/<name>/<version>/json. Read the diff\n"
    "# before rebuilding: the rehearsal at the end of the build is the test of\n"
    "# the new set. pip refuses a line whose hash does not match its file.\n"
)


def release_files(name, version, attempts=6):
    """The files of one release, read from the index; a dropped connection is retried."""
    url = f"{INDEX}/{name}/{version}/json"
    last = None
    for attempt in range(attempts):
        if attempt:
            time.sleep(1 + attempt)
        try:
            with urllib.request.urlopen(url, timeout=30) as response:
                return json.load(response)["urls"]
        except urllib.error.HTTPError as e:
            if e.code == 404:
                sys.exit(f"{name}=={version}: the index has no such release")
            last = e
        except (urllib.error.URLError, http.client.HTTPException, OSError, ValueError) as e:
            last = e
    sys.exit(f"{url}: {last}")


def main():
    lines = []
    for line in sys.stdin:
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        if "==" not in line:
            sys.exit(f"not an exact pin: {line!r}")
        name, version = line.split("==", 1)
        files = release_files(name, version)
        if not files:
            sys.exit(f"{line}: the index holds no file for this release")
        lines.append(f"{name}=={version} \\")
        for f in files:
            lines.append(f"    --hash=sha256:{f['digests']['sha256']} \\")
        lines[-1] = lines[-1][:-2]
    if not lines:
        sys.exit("no packages on stdin: was the image built?")
    sys.stdout.write(HEADER + "\n" + "\n".join(lines) + "\n")


if __name__ == "__main__":
    main()
