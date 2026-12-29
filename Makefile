# hq-IPlauncher 构建与测试
DIST := dist
LDFLAGS := -s -w
GO ?= go

.PHONY: all windows linux test vet race fuzz clean

all: windows linux

windows:
	@mkdir -p $(DIST)
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 $(GO) build -trimpath -ldflags "$(LDFLAGS) -H windowsgui" -o $(DIST)/hq-IPlauncher.exe ./cmd/hq-IPlauncher

linux:
	@mkdir -p $(DIST)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/hq-IPlauncher-server_linux_amd64 ./cmd/hq-IPlauncher-server
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/hq-IPlauncher-server_linux_arm64 ./cmd/hq-IPlauncher-server

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

race:
	CGO_ENABLED=1 $(GO) test -race ./...

fuzz:
	$(GO) test ./internal/proto -run=^$$ -fuzz=FuzzDecodeCode -fuzztime=30s
	$(GO) test ./internal/proto -run=^$$ -fuzz=FuzzReadJSON -fuzztime=30s
	$(GO) test ./internal/config -run=^$$ -fuzz=FuzzParseConfig -fuzztime=30s

clean:
	rm -rf $(DIST)
