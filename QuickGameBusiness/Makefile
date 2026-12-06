.PHONY: test race vet build build-demo test-demo run generate generate-protocol check test-db test-scene generate-config generate-models generate-storage tools storage-tools check-generated
# 构建与生成由根入口维护版本；运行目录仍为本游戏项目。
test:
	GOWORK=off go test ./...
race:
	GOWORK=off go test -race ./...
vet:
	GOWORK=off go vet ./...
run:
	GOWORK=off go run ./cmd/server
build build-demo test-demo generate generate-protocol check test-db test-scene generate-config generate-models generate-storage tools storage-tools check-generated:
	$(MAKE) -C .. $@
