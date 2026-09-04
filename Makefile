BINARY := dist/teldeck
VERSION ?= dev

.PHONY: test build verify docker-config fnos-package fnos-contract

test:
	go test ./...

build:
	mkdir -p dist
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o $(BINARY) ./cmd/teldeck

verify: test build
	go vet ./...

docker-config:
	docker compose config --quiet
	bash ./tests/compose_network_contract.sh

fnos-contract:
	python3 ./tests/fnos_packaging_contract_test.py

fnos-package: fnos-contract
	bash ./packaging/fnos/build.sh
