export GOWORK := off

.PHONY: tools build-excelgen build-protocolgen generate generate-config generate-models generate-protocol check check-models test run run-framesync

tools: build-excelgen build-protocolgen

build-excelgen:
	cd server && go build -o ../config/excelgen github.com/luguanlin1992/quickgame-oss/QuickGameCore/cmd/excelgen

build-protocolgen:
	cd server && go build -o ../proto/protocolgen github.com/luguanlin1992/quickgame-oss/QuickGameCore/cmd/protocolgen

generate: generate-config generate-models generate-protocol

generate-config: build-excelgen
	./config/excelgen

generate-models:
	cd server && go run github.com/luguanlin1992/quickgame-oss/QuickGameCore/cmd/modelgen -source models -migrations internal/projectmigration/migrations

generate-protocol: build-protocolgen
	./proto/protocolgen

check: build-protocolgen test
	./proto/protocolgen -check
	$(MAKE) check-models

check-models:
	cd server && go run github.com/luguanlin1992/quickgame-oss/QuickGameCore/cmd/modelgen -source models -migrations internal/projectmigration/migrations -check

test:
	cd server && go test ./...
	cd client && npm test

run:
	cd server && go run ./cmd/server

run-framesync:
	cd server && go run ./cmd/framesync
