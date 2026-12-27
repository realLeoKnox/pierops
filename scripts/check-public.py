#!/usr/bin/env python3
"""Fail on common credential patterns or local-only files in publishable Git refs."""

from __future__ import annotations

import pathlib
import re
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parents[1]
FORBIDDEN_PATHS = (
    re.compile(r"(^|/)(\.env(\.[^/]+)?|id_rsa|id_ed25519)$", re.I),
    re.compile(r"^(frontend|bin|\.local)/"),
    re.compile(r"(^|/)(data|cache|node_modules)/"),
    re.compile(r"\.(db|sqlite|pem|p12|pfx|key)$", re.I),
)
SECRET_PATTERNS = {
    "private-key": re.compile(rb"-----BEGIN (?:RSA |EC |OPENSSH )?PRIVATE KEY-----"),
    "github-token": re.compile(rb"(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{50,})"),
    "aws-access-key": re.compile(rb"(?:AKIA|ASIA)[A-Z0-9]{16}"),
    "slack-token": re.compile(rb"xox[baprs]-[A-Za-z0-9-]{20,}"),
    "api-secret": re.compile(rb"sk-[A-Za-z0-9_-]{30,}"),
}


def git(*args: str) -> bytes:
    return subprocess.check_output(["git", *args], cwd=ROOT)


def content_issues(data: bytes) -> tuple[str, ...]:
    issues = []
    if data.startswith(b"SQLite format 3\x00"):
        issues.append("SQLite database")
    for name, pattern in SECRET_PATTERNS.items():
        if pattern.search(data):
            issues.append(f"possible {name}")
    return tuple(issues)


def inspect(path: str, issues: tuple[str, ...], source: str, findings: set[str]) -> None:
    if any(rule.search(path) for rule in FORBIDDEN_PATHS):
        findings.add(f"{source}: forbidden path: {path}")
    for issue in issues:
        findings.add(f"{source}: {issue}: {path}")


def read_blob(reader, oid: bytes) -> bytes:
    # One request at a time keeps both pipes bounded even for large objects.
    reader.stdin.write(oid + b"\n")
    reader.stdin.flush()
    header = reader.stdout.readline().split()
    if len(header) != 3 or header[:2] != [oid, b"blob"] or not header[2].isdigit():
        raise RuntimeError("Git object missing or invalid during public check")
    size = int(header[2])
    data = reader.stdout.read(size)
    if len(data) != size or reader.stdout.read(1) != b"\n":
        raise RuntimeError("Truncated Git object during public check")
    return data


def inspect_history(reader, findings: set[str]) -> None:
    # Only content findings are invariant across commits. A rename can introduce
    # a forbidden path even for an already inspected, clean blob.
    cache: dict[bytes, tuple[str, ...]] = {}
    for raw_ref in git("rev-list", "--all").splitlines():
        ref = raw_ref.decode("ascii")
        source = f"commit {ref[:10]}"
        for entry in git("ls-tree", "-r", "-z", ref).split(b"\x00"):
            if not entry:
                continue
            metadata, raw_path = entry.split(b"\t", 1)
            _, kind, oid = metadata.split(b" ")
            if kind != b"blob":
                continue
            if oid not in cache:
                cache[oid] = content_issues(read_blob(reader, oid))
            inspect(raw_path.decode("utf-8", "surrogateescape"), cache[oid], source, findings)


def main() -> int:
    findings: set[str] = set()
    for raw_path in git("ls-files", "-z").split(b"\x00"):
        if not raw_path:
            continue
        path = raw_path.decode("utf-8", "surrogateescape")
        file_path = ROOT / path
        if file_path.is_file():
            inspect(path, content_issues(file_path.read_bytes()), "working tree", findings)

    with subprocess.Popen(["git", "cat-file", "--batch"], cwd=ROOT,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as reader:
        inspect_history(reader, findings)
    if reader.returncode:
        raise subprocess.CalledProcessError(reader.returncode, reader.args)

    for finding in sorted(findings):
        print(finding, file=sys.stderr)
    if findings:
        print(f"Public repository check failed: {len(findings)} finding(s)", file=sys.stderr)
        return 1
    print("Public repository check passed (tracked tree and reachable commits).")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
