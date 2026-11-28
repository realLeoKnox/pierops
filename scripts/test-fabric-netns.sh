#!/usr/bin/env sh
set -eu

# Run the real 3-node Linux Network Namespace PierOps Fabric integration test.
# Requires root (CAP_NET_ADMIN), iproute2, wireguard-tools, nftables, python3, and Go 1.26+.
ROOT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
cd "${ROOT_DIR}/agent"
GOWORK=off go test -tags=integration -v -count=1 ./internal/nethelper -run TestLinuxNetnsThreeNodeStarFabric
