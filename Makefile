SHELL := /bin/sh

.PHONY: all frontend hub pki-tool config-tool agent net-helper agent-linux hub-candidate stub-frontend test test-race vet fmt-check protocol-check ui-check clarity-check vuln check-public clean

all: frontend hub pki-tool config-tool agent net-helper

frontend:
	./scripts/build-frontend.sh

hub: frontend
	mkdir -p bin
	cd hub && GOWORK=off go build -o ../bin/pierops-hub .

pki-tool:
	mkdir -p bin
	cd hub && GOWORK=off go build -o ../bin/pierops-pki ./cmd/pierops-pki

config-tool:
	mkdir -p bin
	cd hub && GOWORK=off go build -o ../bin/pierops-config ./cmd/pierops-config

agent:
	mkdir -p bin
	cd agent && GOWORK=off go build -o ../bin/pierops-agent .

net-helper:
	mkdir -p bin
	cd agent && GOWORK=off go build -o ../bin/pierops-net-helper ./cmd/net-helper

hub-candidate:
	python3 scripts/test-package-hub.py
	python3 scripts/package-hub.py

agent-linux:
	./scripts/package-agent.sh

# Hub packages embed the default theme. Tests and static analysis use a
# placeholder archive when the real frontend has not been built; an existing
# archive is never overwritten.
stub-frontend:
	cd hub && GOWORK=off go run ./internal/stubfrontend

# Full suites. Disable result caching: process tests build the other module
# through its CLI, so its sources are not normal Go test dependencies.
# Tests that need public hosts and raw ICMP sockets are skipped
# unless PIEROPS_NETWORK_TESTS=1; command execution tests skip under root.
test: stub-frontend
	cd hub && GOWORK=off go test -count=1 -v ./...
	cd agent && GOWORK=off go test -count=1 ./...

test-race: stub-frontend
	cd hub && GOWORK=off go test -count=1 -race ./web/api/terminal ./pkg/jsruntime ./utils ./web/public ./web/api/admin ./pkg/rpc ./web/security ./web/rpc/jsonrpc ./web/provisioning ./internal/provisioning ./cmd/pierops-config ./internal/configkey ./internal/password ./internal/requestlimit ./database/accounts ./web/api/public ./internal/access ./internal/audit ./internal/pki ./internal/enrollment ./internal/machine ./internal/mtlstransport ./internal/server ./web/machine ./web/api/client ./web/connection ./web/docker ./web/filemanager ./database/clients ./database/tasks ./web/agent ./internal/fabric ./web/fabric ./web/enrollment ./web/platform ./protocol/v2 ./web/router
	cd agent && GOWORK=off go test -count=1 -race ./cmd/flags ./internal/provisioning ./internal/configkey ./internal/delivery ./internal/localpolicy ./internal/wireguard ./internal/nethelper ./internal/enrollment ./internal/mtlstransport ./protocol/v2 ./server

vet: stub-frontend
	cd hub && GOWORK=off go vet ./...
	cd agent && GOWORK=off go vet ./...
	cd agent && GOWORK=off GOOS=windows go vet ./...

# Upstream files are left as imported to keep future syncs reviewable; only
# PierOps-owned packages are held to gofmt here.
PIEROPS_GO_DIRS := hub/web/router/provisioning_test.go hub/web/provisioning hub/internal/provisioning hub/internal/configkey agent/cmd/plan_install.go agent/cmd/plan_install_test.go hub/utils/secret.go hub/utils/secret_test.go hub/web/api/client/autoDiscovery.go hub/web/api/client/discovery_name_test.go hub/web/api/admin/backup_whitelist.go hub/web/api/admin/download.go hub/web/api/admin/theme.go hub/web/api/admin/archive_boundaries_test.go hub/utils/gin.go hub/utils/gin_test.go hub/web/api/admin/2fa.go hub/web/api/public/oauth.go hub/pkg/rpc/parse.go hub/pkg/rpc/batch_limit_test.go hub/web/security hub/web/rpc/jsonrpc/budget_test.go hub/web/rpc/jsonrpc/admin.sensitive.go hub/internal/password hub/internal/requestlimit hub/database/accounts hub/web/api/public/login.go hub/web/api/public/login_limit.go hub/web/api/public/login_security_test.go hub/internal/access hub/internal/audit hub/internal/fabric hub/internal/pki hub/internal/enrollment hub/internal/machine hub/internal/mtlstransport hub/web/machine hub/web/api/AuthSensitive.go hub/web/api/Auth.go hub/web/api/WebSocket.go hub/web/api/principal.go hub/web/api/client/report_v2.go hub/web/api/terminal/terminal.go hub/web/connection hub/web/rpc/jsonrpc/transport.go hub/web/rpc/jsonrpc/common.go hub/database/clients/report.go hub/database/tasks/tasks.go hub/database/tasks/tasks_test.go hub/internal/provisioninge2e hub/internal/server/provisioning.go hub/internal/server/provisioning_test.go hub/internal/server/app.go hub/internal/server/bootstrap.go hub/internal/server/runtime.go hub/internal/server/proxies.go hub/internal/server/proxies_test.go hub/internal/server/listener.go hub/internal/server/listener_test.go hub/internal/stubfrontend hub/cmd/pierops-pki hub/cmd/pierops-config hub/protocol hub/web/agent hub/web/docker hub/web/fabric hub/web/enrollment hub/web/platform agent/internal agent/protocol agent/cmd/net-helper agent/cmd/config_init.go agent/cmd/config_trust.go agent/cmd/config_review.go agent/cmd/enroll.go agent/cmd/root.go agent/cmd/flags agent/server/provisioning.go agent/server/monitoring_schedule.go agent/server/monitoring_schedule_test.go agent/server/transport.go agent/server/transport_test.go agent/server/websocket.go agent/server/basicInfo.go agent/server/files.go agent/server/task.go agent/server/docker.go agent/server/fabric.go agent/server/file_stream.go

fmt-check:
	@test -z "$$(gofmt -l agent/cmd/warning.go agent/cmd/warning_test.go agent/cmd/warn_linux.go hub/web/rpc/jsonrpc/admin.task.go)"
	@unformatted=$$(gofmt -l $(PIEROPS_GO_DIRS)); if [ -n "$$unformatted" ]; then echo "gofmt needed:"; echo "$$unformatted"; exit 1; fi

# The ticket format is security-critical and duplicated on purpose (see
# docs/ARCHITECTURE.md). The two copies must not drift.
protocol-check:
	cmp hub/protocol/v2/inspection.go agent/protocol/v2/inspection.go
	cmp hub/protocol/v2/config_recovery_test.go agent/protocol/v2/config_recovery_test.go
	cmp hub/protocol/v2/config_recovery.go agent/protocol/v2/config_recovery.go
	cmp hub/protocol/v2/config_trust.go agent/protocol/v2/config_trust.go
	cmp hub/protocol/v2/config_trust_test.go agent/protocol/v2/config_trust_test.go
	cmp hub/protocol/v2/ticket.go agent/protocol/v2/ticket.go
	cmp hub/protocol/v2/ticket_test.go agent/protocol/v2/ticket_test.go
	cmp hub/protocol/v2/startup_redaction.go agent/protocol/v2/startup_redaction.go
	cmp hub/protocol/v2/startup_redaction_test.go agent/protocol/v2/startup_redaction_test.go
	cmp hub/protocol/v2/provisioning.go agent/protocol/v2/provisioning.go
	cmp hub/protocol/v2/provisioning_test.go agent/protocol/v2/provisioning_test.go
	cmp hub/protocol/v2/config_signature.go agent/protocol/v2/config_signature.go
	cmp hub/protocol/v2/config_signature_test.go agent/protocol/v2/config_signature_test.go
	cmp hub/protocol/v2/config_sync.go agent/protocol/v2/config_sync.go
	cmp hub/protocol/v2/config_sync_test.go agent/protocol/v2/config_sync_test.go
	cmp hub/protocol/v2/config_active.go agent/protocol/v2/config_active.go
	cmp hub/protocol/v2/config_active_test.go agent/protocol/v2/config_active_test.go
	cmp hub/protocol/v2/config_ack.go agent/protocol/v2/config_ack.go
	cmp hub/protocol/v2/config_ack_test.go agent/protocol/v2/config_ack_test.go
	cmp hub/internal/configkey/file.go agent/internal/configkey/file.go
	cmp hub/internal/configkey/file_unix.go agent/internal/configkey/file_unix.go
	cmp hub/internal/configkey/file_other.go agent/internal/configkey/file_other.go
	cmp hub/internal/configkey/file_test.go agent/internal/configkey/file_test.go

# Run after a Clarity build in a disposable checkout. Do not overwrite the artifact under test.
clarity-check:
	@test -n "$$CHROME_BIN" && test -x "$$CHROME_BIN" || { echo 'Set CHROME_BIN to a Chrome executable'; exit 1; }
	@set -eu; page=frontend/dist/pierops-clarity.html; tmp=$$(mktemp -d); trap 'rm -f "$$tmp/page" "$$tmp/dist.tar"; rmdir "$$tmp"' EXIT; \
	node web/clarity/build.mjs "$$tmp/page"; cmp "$$page" "$$tmp/page"; \
	zstd -dc hub/web/public/defaultTheme/dist.tar.zst > "$$tmp/dist.tar"; \
	tar -xOf "$$tmp/dist.tar" ./pierops-clarity.html | cmp - "$$page"
	node scripts/test-clarity-browser.mjs
	node scripts/test-clarity-tools.mjs
	node scripts/test-clarity-admin.mjs
	node scripts/test-clarity-four.mjs
	cd hub && GOWORK=off go test -tags claritybrowser -count=1 -run '^TestClarityBrowserContract$$' ./web/router

ui-check:
	python3 scripts/test-package-hub.py
	python3 scripts/test-fabric-handoff.py
	node --check hub/web/platform/docker.js
	node --check hub/web/platform/ops.js
	node --check hub/web/platform/identity.js
	node --check hub/web/platform/dashboard.js
	node --check hub/web/platform/fabric.js
	node --check hub/web/platform/fabric-history.js
	node --check hub/web/platform/fabric-alerts.js
	node --check hub/web/platform/fabric-patrol.js
	node --check hub/web/platform/fabric-overview.js
	node --test scripts/test-access.mjs scripts/test-terminal.mjs scripts/test-ops.mjs scripts/test-identity-candidate.mjs scripts/test-fabric-lifecycle.mjs

vuln: stub-frontend
	cd hub && GOWORK=off go run golang.org/x/vuln/cmd/govulncheck@latest ./...
	cd agent && GOWORK=off go run golang.org/x/vuln/cmd/govulncheck@latest ./...

check-public:
	python3 scripts/test-check-public.py
	python3 scripts/check-public.py

clean:
	rm -rf bin frontend/dist hub/web/public/defaultTheme
