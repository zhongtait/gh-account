APP=gha
VERSION?=dev
GO?=go
DIST?=dist

GH_VERSION?=latest

.PHONY: all build test lint fmt tidy clean release run update-gh

all: test build

build:
	@if [ "$(GOOS)" = "windows" ]; then \
		if command -v goversioninfo >/dev/null 2>&1; then \
			echo "Building for Windows with version info..."; \
			cd cmd/gha && goversioninfo -o resource.syso; \
		else \
			echo "goversioninfo not found; building Windows binary without embedded version info"; \
		fi; \
	fi
	$(GO) build -ldflags "-X github.com/zhongtait/gh-account/cmd.version=$(VERSION)" -o bin/$(APP) ./cmd/gha
	@if [ "$(GOOS)" = "windows" ]; then \
		rm -f cmd/gha/resource.syso; \
	fi

run:
	$(GO) run ./cmd/gha

test:
	$(GO) test ./...

fmt:
	$(GO) fmt ./...

tidy:
	$(GO) mod tidy

lint:
	@command -v golangci-lint >/dev/null 2>&1 && golangci-lint run ./... || $(GO) vet ./...

clean:
	rm -rf bin $(DIST)

release:
	./scripts/build-release.sh $(VERSION)

# Regenerate internal/ghman/pinned.go for a gh release (default: latest).
update-gh:
	$(GO) run scripts/update-gh-pin.go $(GH_VERSION)
