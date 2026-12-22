BINARY := dist/teldeck
VERSION ?= 2.1.0
LDFLAGS := -s -w -X main.version=$(VERSION)
DOTNET ?= $(shell command -v dotnet 2>/dev/null || echo /opt/dotnet8/dotnet)

.PHONY: test build cross-build windows-native android-apk verify docker-config fnos-contract fnos-package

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

windows-native:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H windowsgui -X main.version=$(VERSION)" -o dist/teldeck-engine-windows-amd64.exe ./cmd/teldeck
	$(DOTNET) publish clients/windows/Teldeck.Desktop.csproj -c Release -r win-x64 --self-contained true -o dist/win-publish
	mv -f dist/win-publish/Teldeck.exe dist/Teldeck-Windows-x64.exe
	rm -rf dist/win-publish

android-apk:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/libteldeck_engine_arm64.so ./cmd/teldeck
	APK_OUT="$(PWD)/dist/Teldeck-Android-arm64.apk" bash ./clients/android/build-apk.sh

verify: test build
	go vet ./...

docker-config:
	docker compose config --quiet
	bash ./tests/compose_network_contract.sh

fnos-contract:
	python3 ./tests/fnos_packaging_contract_test.py

fnos-package: fnos-contract
	bash ./packaging/fnos/build.sh
