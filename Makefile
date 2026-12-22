BINARY := dist/teldeck
VERSION ?= dev
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: test build cross-build verify docker-config fnos-contract fnos-package

test:
	go test ./...

build:
	mkdir -p dist
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/teldeck

cross-build:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/teldeck-linux-amd64 ./cmd/teldeck
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/teldeck-linux-arm64 ./cmd/teldeck
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/teldeck-darwin-arm64 ./cmd/teldeck
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/teldeck-windows-amd64.exe ./cmd/teldeck

verify: test build
	go vet ./...

docker-config:
	docker compose config --quiet
	bash ./tests/compose_network_contract.sh

fnos-contract:
	python3 ./tests/fnos_packaging_contract_test.py

fnos-package: fnos-contract
	bash ./packaging/fnos/build.sh
