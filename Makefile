OUTPUT ?= bin/coolship
export OUTPUT

.PHONY: build clean check check-format vet test test-race build-all shellcheck test-installer e2e

build:
	@version=$$(git describe --tags --always --dirty 2>/dev/null || echo dev); \
	./scripts/go build -trimpath -ldflags "-s -w -X main.version=$$version" -o "$$OUTPUT" .

clean:
	rm -f -- "$$OUTPUT"

check: check-format vet test test-race build-all shellcheck test-installer

check-format:
	@unformatted=$$(git ls-files -z -- '*.go' | xargs -0 gofmt -l) || exit 1; \
	if [ -n "$$unformatted" ]; then \
		printf 'These files need gofmt:\n%s\n' "$$unformatted" >&2; \
		exit 1; \
	fi

vet:
	./scripts/go vet ./...

test:
	./scripts/go test ./...

test-race:
	./scripts/go test -race ./...

build-all:
	./scripts/go build ./...

shellcheck:
	shellcheck --exclude=SC1007 scripts/*

test-installer:
	sh scripts/install_test.sh

e2e:
	./scripts/e2e
