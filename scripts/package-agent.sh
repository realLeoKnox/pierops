#!/bin/sh
set -eu
project_dir=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$project_dir"
# Never label modified Agent source as a committed build.
if ! git diff --quiet HEAD -- agent packaging/agent docs/AGENT-POLICY.md; then
    echo 'Commit Agent source, templates and policy before packaging.' >&2
    exit 1
fi
source_commit=$(git rev-parse HEAD)
source_short=$(git rev-parse --short=12 "$source_commit")
version="pierops-acceptance-$source_short"
# Only build committed inputs, including embedded files and packaging templates.
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
git archive --format=tar "$source_commit" agent packaging/agent docs/AGENT-POLICY.md > "$stage/input.tar"
tar -xf "$stage/input.tar" -C "$stage"
toolchain=$(GOWORK=off go -C "$stage/agent" env GOVERSION)
output_dir="$project_dir/bin/releases/$version"
mkdir -p "$output_dir"
for agent_arch in amd64 arm64; do
    echo "Building Linux Agent: $agent_arch"
    GOWORK=off GOOS=linux GOARCH="$agent_arch" CGO_ENABLED=0 \
        go -C "$stage/agent" build -trimpath \
        -ldflags="-X github.com/komari-monitor/komari-agent/update.CurrentVersion=$version" \
        -o "$output_dir/pierops-agent-linux-$agent_arch" .
    GOWORK=off GOOS=linux GOARCH="$agent_arch" CGO_ENABLED=0 \
        go -C "$stage/agent" build -trimpath -ldflags="-s -w" \
        -o "$output_dir/pierops-net-helper-linux-$agent_arch" ./cmd/net-helper
done
python3 - "$stage" "$output_dir" "$source_commit" "$version" "$toolchain" <<'PY'
import hashlib, json, pathlib, shutil, sys, tarfile, tempfile
from datetime import datetime, timezone
root, out = map(pathlib.Path, sys.argv[1:3])
commit, version, toolchain = sys.argv[3:6]
checksums = []
for arch in ('amd64', 'arm64'):
    name = f'{version}-linux-{arch}'
    with tempfile.TemporaryDirectory(prefix='pierops-package-') as work:
        bundle = pathlib.Path(work) / name
        bundle.mkdir()
        shutil.copy2(out / f'pierops-agent-linux-{arch}', bundle / 'pierops-agent')
        shutil.copy2(out / f'pierops-net-helper-linux-{arch}', bundle / 'pierops-net-helper')
        for binary in ('pierops-agent', 'pierops-net-helper'):
            with (bundle / binary).open('rb') as f:
                header = f.read(20)
            if header[:6] != b'\x7fELF\x02\x01' or int.from_bytes(header[18:20], 'little') != {'amd64':62, 'arm64':183}[arch]:
                raise SystemExit(f'Unexpected architecture for {binary} ({arch})')
        for filename in ('README.md', 'agent.monitoring.example.json', 'agent.readonly.example.json',
                         'net-helper.example.json', 'pierops-agent.service.example',
                         'pierops-net-helper.service.example'):
            shutil.copy2(root / 'packaging/agent' / filename, bundle / filename)
        shutil.copy2(root / 'docs/AGENT-POLICY.md', bundle / 'AGENT-POLICY.md')
        shutil.copy2(root / 'agent/LICENSE', bundle / 'LICENSE')
        (bundle / 'BUILD.json').write_text(json.dumps({
            'project': 'PierOps', 'stage': 'acceptance', 'go_version': toolchain, 'source_commit': commit,
            'version': version, 'os': 'linux', 'arch': arch, 'cgo_enabled': False,
            'built_at_utc': datetime.now(timezone.utc).isoformat(),
            'validation': 'cross-compiled; real Linux/VPS runtime not verified'
        }, ensure_ascii=False, indent=2) + '\n')
        (bundle / 'SHA256SUMS').write_text(''.join(
            f'{hashlib.sha256(item.read_bytes()).hexdigest()}  {item.name}\n'
            for item in sorted(bundle.iterdir()) if item.is_file()))
        archive = out / f'{name}.tar.gz'
        with tarfile.open(archive, 'w:gz') as tar: tar.add(bundle, arcname=name)
        checksums.append(f'{hashlib.sha256(archive.read_bytes()).hexdigest()}  {archive.name}')
(out / 'SHA256SUMS').write_text('\n'.join(checksums) + '\n')
print(f'Packages: {out}')
PY
