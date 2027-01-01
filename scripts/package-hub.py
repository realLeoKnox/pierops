#!/usr/bin/env python3
"""Build a local Hub candidate from committed inputs or check an existing image."""

import argparse
import json
import os
from pathlib import Path
import re
import secrets
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
INPUTS = ["Dockerfile.hub", ".dockerignore", "hub", "scripts", "web/clarity"]
REVISION = "org.opencontainers.image.revision"
FRONTEND = "io.pierops.frontend"
NOTIFICATIONS = "io.pierops.notifications"


def check(condition, message):
    if not condition:
        raise ValueError(message)


def inspect_image(image_id, commit, notifications, frontend):
    check(re.fullmatch(r"sha256:[0-9a-f]{64}", image_id), "expected full local image ID")
    raw = subprocess.check_output(["docker", "image", "inspect", image_id], cwd=ROOT)
    image, = json.loads(raw)
    config = image["Config"]
    labels = config.get("Labels") or {}
    check(image["Id"] == image_id, "local image ID mismatch")
    check(labels.get(REVISION) == commit, "Hub source revision mismatch")
    check(labels.get(NOTIFICATIONS) == notifications, "notification build option mismatch")
    check(frontend in ("legacy", "clarity") and labels.get(FRONTEND) == frontend, "frontend build option mismatch")
    check(config["User"] == "pierops", "unexpected Hub runtime user")
    check(image["Os"] == "linux" and image["Architecture"] in ("amd64", "arm64"),
          "unsupported pilot image platform")
    # Do not publish Docker's full inspection result (environment, paths, etc.).
    return dict(project="PierOps", stage="acceptance", source_commit=commit,
                image_id=image_id, os=image["Os"], arch=image["Architecture"],
                frontend=frontend, notifications=notifications == "true", user=config["User"])


def build(commit, notifications, frontend="legacy"):
    check(frontend in ("legacy", "clarity"), "unknown frontend")
    subprocess.run(["git", "diff", "--quiet", commit, "--", *INPUTS], cwd=ROOT, check=True)
    # Resolve the actual local image ID. BuildKit's output digest can
    # identify a manifest instead of the image configuration.
    tag = f"pierops-hub:pilot-{commit[:12]}-{secrets.token_hex(6)}"
    with tempfile.TemporaryFile() as archive:
        subprocess.run(["git", "archive", "--format=tar", commit, *INPUTS],
                       cwd=ROOT, stdout=archive, check=True)
        archive.seek(0)
        subprocess.run(["docker", "build", "--tag", tag,
                        "--label", f"{FRONTEND}={frontend}",
                        "--build-arg", f"PIEROPS_FRONTEND={frontend}",
                        "--label", f"{REVISION}={commit}",
                        "--build-arg", f"PIEROPS_REVISION={commit}",
                        "--label", f"{NOTIFICATIONS}={notifications}",
                        "--build-arg", f"PIEROPS_NOTIFICATIONS={notifications}",
                        "-f", "Dockerfile.hub", "-"], stdin=archive, cwd=ROOT, check=True)
    image_id = subprocess.check_output(
        ["docker", "image", "inspect", "--format", "{{.Id}}", tag], cwd=ROOT
    ).decode().strip()
    manifest = inspect_image(image_id, commit, notifications, frontend)
    directory = ROOT / "bin" / "releases" / tag.split(":")[1]
    directory.mkdir(parents=True, exist_ok=True)
    path = directory / "BUILD.json"
    path.write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
    print(f"Local image {tag} ({image_id})")
    print(f"Manifest {path}")


def verify(manifest, commit, notifications, agent, frontend="legacy"):
    actual = inspect_image(manifest["image_id"], commit, notifications, frontend)
    check(type(manifest["notifications"]) is bool and actual == manifest, "Hub manifest differs from local image")
    if agent is not None:
        check(agent["project"] == "PierOps" and agent["stage"] == "acceptance" and
              agent["source_commit"] == commit and agent["os"] == "linux" and
              agent["arch"] in ("amd64", "arm64"), "Agent bundle metadata mismatch")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--verify", type=Path, help="check a Hub BUILD.json against HEAD and local Docker")
    parser.add_argument("--agent", type=Path, help="also compare extracted Agent BUILD.json")
    parser.add_argument("--notifications", action="store_true", help="build or require notification support")
    parser.add_argument("--frontend", choices=("legacy", "clarity"),
                        default=os.getenv("PIEROPS_FRONTEND", "legacy"), help="build or require the selected UI")
    args = parser.parse_args()
    if args.agent and not args.verify:
        parser.error("--agent requires --verify")
    notifications = "true" if args.notifications else "false"
    try:
        commit = subprocess.check_output(["git", "rev-parse", "--verify", "HEAD"], cwd=ROOT).decode().strip()
        if args.verify:
            agent = json.loads(args.agent.read_bytes()) if args.agent else None
            verify(json.loads(args.verify.read_bytes()), commit, notifications, agent, args.frontend)
            print("Candidate metadata matches HEAD. Runtime and binary checks still required.")
        else:
            build(commit, notifications, args.frontend)
    except (OSError, subprocess.CalledProcessError, ValueError, TypeError, KeyError, AttributeError) as exc:
        parser.exit(1, f"Candidate check failed: {exc}\n")


if __name__ == "__main__":
    main()
