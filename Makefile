GO ?= go
PROTOC ?= protoc
CORE_REVISION ?= HEAD
CORE_PROXY_DIR ?= $(CURDIR)/bin/go-proxy
PROTOC_GEN_GO_VERSION := v1.36.6
PROTOC_GEN_GO_GRPC_VERSION := v1.5.1
PROTOC_VERSION := 35.0
SQLC_VERSION := v1.31.1
SQLC ?= $(CURDIR)/bin/sqlc
export GOWORK := off
export PATH := $(CURDIR)/bin:$(PATH)

.PHONY: test test-server test-demo test-db test-commands test-scene race vet check check-consumers build build-demo build-gui run generate generate-protocol generate-internal-protocol generate-config generate-storage generate-models check-generated check-protocol-tools tools storage-tools clean
# 按 module 分别验证，避免工作区掩盖独立构建问题。
test: test-server
	$(GO) -C client test ./...
test-server:
	$(GO) -C QuickGameCore test ./...
	$(GO) -C QuickGameBusiness test ./...
	$(GO) -C QuickGameBusiness/examples/minimal test ./...
test-demo: test-server
	$(GO) -C client test ./cmd/client ./cmd/loadtest ./internal/clientconfig
race:
	$(GO) -C QuickGameCore test -race ./...
	$(GO) -C QuickGameBusiness test -race ./...
	$(GO) -C QuickGameBusiness/examples/minimal test -race ./...
	$(GO) -C client test -race ./...
vet:
	$(GO) -C QuickGameCore vet ./...
	$(GO) -C QuickGameBusiness vet ./...
	$(GO) -C QuickGameBusiness/examples/minimal vet ./...
	$(GO) -C client vet ./...
check: test race vet check-generated check-consumers
check-consumers:
	$(GO) -C QuickGameCore build ./...
	$(GO) -C QuickGameBusiness build ./...
	$(GO) -C QuickGameBusiness/examples/minimal build ./...
	$(GO) -C client build ./...
.PHONY: package-core test-core-module smoke-demo
package-core:
	./scripts/package-core.sh "$(CORE_REVISION)" "$(CORE_PROXY_DIR)"

test-core-module:
	GO="$(GO)" ./scripts/test-core-module.sh "$(CORE_REVISION)"

smoke-demo: build-demo
	python3 scripts/smoke-demo.py

build: check-consumers build-demo build-gui
	$(GO) -C QuickGameCore build -o ../bin/excelgen ./cmd/excelgen
	$(GO) -C QuickGameCore build -o ../bin/gamegen ./cmd/gamegen
	$(GO) -C QuickGameCore build -o ../bin/modelgen ./cmd/modelgen
	$(GO) -C QuickGameCore build -o ../bin/protocolgen ./cmd/protocolgen
	$(GO) -C client build -o ../bin/loadtest ./cmd/loadtest
	$(GO) -C QuickGameBusiness build -o ../bin/db ./cmd/db
	$(GO) -C QuickGameBusiness build -o ../bin/scene-server ./cmd/scene-server
	$(GO) -C QuickGameBusiness/examples/minimal build -o ../../../bin/minimal-server ./cmd/server
build-demo:
	$(GO) -C QuickGameBusiness build -o ../bin/server ./cmd/server
	$(GO) -C QuickGameBusiness build -o ../bin/ticket ./cmd/ticket
	$(GO) -C client build -o ../bin/client ./cmd/client
build-gui:
	$(GO) -C client build -o ../bin/gui-client ./cmd/gui-client
run:
	$(GO) -C QuickGameBusiness run ./cmd/server
tools:
	GOBIN="$(CURDIR)/bin" $(GO) install google.golang.org/protobuf/cmd/protoc-gen-go@$(PROTOC_GEN_GO_VERSION)
	GOBIN="$(CURDIR)/bin" $(GO) install google.golang.org/grpc/cmd/protoc-gen-go-grpc@$(PROTOC_GEN_GO_GRPC_VERSION)
storage-tools:
	GOBIN="$(CURDIR)/bin" $(GO) install github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION)
generate: generate-protocol generate-internal-protocol generate-config generate-storage
generate-models:
	$(GO) -C QuickGameBusiness run github.com/luguanlin1992/quickgame-oss/QuickGameCore/cmd/modelgen
generate-storage: generate-models
	@test "$$($(SQLC) version)" = "$(SQLC_VERSION)" || (echo '请执行 make storage-tools 安装固定版本 sqlc'; exit 1)
	$(SQLC) -f QuickGameBusiness/sqlc.yaml generate
test-db:
	@test -n "$$GAME_TEST_DATABASE_URL" || (echo '请显式设置 GAME_TEST_DATABASE_URL 后运行数据库测试'; exit 1)
	$(GO) -C QuickGameBusiness test -count=1 ./internal/storage/postgres ./internal/app
test-scene:
	./scripts/test-scene.sh
test-commands:
	./scripts/test-player-commands.sh
generate-config:
	$(GO) -C QuickGameBusiness run github.com/luguanlin1992/quickgame-oss/QuickGameCore/cmd/gamegen -format xlsx
check-generated: check-protocol-tools
	$(GO) -C QuickGameBusiness run github.com/luguanlin1992/quickgame-oss/QuickGameCore/cmd/gamegen -format xlsx -check
	$(GO) -C QuickGameBusiness run github.com/luguanlin1992/quickgame-oss/QuickGameCore/cmd/modelgen -check
	PROTOC="$(PROTOC)" python3 scripts/check-protocol.py
	@test "$$($(SQLC) version)" = "$(SQLC_VERSION)" || (echo '请执行 make storage-tools 安装固定版本 sqlc'; exit 1)
	$(SQLC) -f QuickGameBusiness/sqlc.yaml diff
check-protocol-tools:
	@test "$$($(PROTOC) --version)" = "libprotoc $(PROTOC_VERSION)" || (echo '需要 protoc $(PROTOC_VERSION)'; exit 1)
	@test "$$(protoc-gen-go --version)" = "protoc-gen-go $(PROTOC_GEN_GO_VERSION)" || (echo '请执行 make tools 安装固定版本生成器'; exit 1)
	@test "$$(protoc-gen-go-grpc --version)" = "protoc-gen-go-grpc $(PROTOC_GEN_GO_GRPC_VERSION:v%=%)" || (echo '请执行 make tools 安装固定版本 gRPC 生成器'; exit 1)
generate-protocol: check-protocol-tools
	$(PROTOC) -I QuickGameCore/protocol --go_out=QuickGameCore --go_opt=module=github.com/luguanlin1992/quickgame-oss/QuickGameCore --go-grpc_out=QuickGameCore --go-grpc_opt=module=github.com/luguanlin1992/quickgame-oss/QuickGameCore QuickGameCore/protocol/api/framework/v1/framework.proto
	$(GO) -C QuickGameCore build -o ../bin/protocolgen ./cmd/protocolgen
	./bin/protocolgen -config QuickGameBusiness/protocolgen.json -protoc "$(PROTOC)"
	./bin/protocolgen -config QuickGameBusiness/examples/minimal/protocolgen.json -protoc "$(PROTOC)"
generate-internal-protocol: check-protocol-tools
	$(PROTOC) -I QuickGameBusiness --go_out=QuickGameBusiness --go_opt=module=example.local/demo --go-grpc_out=QuickGameBusiness --go-grpc_opt=module=example.local/demo QuickGameBusiness/api/internal/v1/social.proto QuickGameBusiness/api/internal/v1/scene.proto
clean:
	rm -f bin/server bin/client bin/gui-client bin/loadtest bin/ticket bin/gamegen bin/db bin/scene-server bin/excelgen bin/modelgen bin/protocolgen bin/minimal-server

.PHONY: test-push
test-push:
	@test -n "$$GAME_TEST_DATABASE_URL" || (echo '请设置 GAME_TEST_DATABASE_URL'; exit 1)
	@test -n "$$GAME_TEST_ETCD_ENDPOINTS" || (echo '请设置 GAME_TEST_ETCD_ENDPOINTS'; exit 1)
	$(GO) -C QuickGameCore test -race -count=1 ./cluster/notification/... ./cluster/discovery/... ./player ./server/transport ./protocol/wire/clientwire
	$(GO) -C QuickGameBusiness test -race -count=1 ./internal/app ./internal/storage/postgres ./internal/game/notify
