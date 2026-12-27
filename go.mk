# make interop checks that both repositories carry the same Go tooling.
.PHONY: build test race lint verify vuln secrets check bench versions

GOLANGCI := github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
GITLEAKS := github.com/zricethezav/gitleaks/v8@v8.30.1
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.11.0
FUZZTIME ?= 10s

build:
	go build -mod=readonly -trimpath -o $(BINARY) .

test:
	go test -mod=readonly ./...

race:
	go test -mod=readonly -race -cover ./...

lint:
	@files="$$(gofmt -l .)" || exit 1; if [ -n "$$files" ]; then echo "Run gofmt on $$files"; exit 1; fi
	go vet -mod=readonly ./...
	go run $(GOLANGCI) run ./...

verify:
	go mod tidy -diff
	go mod verify

versions:
	@go list -mod=readonly -m -f 'go {{.GoVersion}}'
	@go list -mod=readonly -m github.com/aws/aws-sdk-go-v2 github.com/aws/smithy-go github.com/google/go-cmp golang.org/x/time

vuln:
	go run $(GOVULNCHECK) ./...

secrets:
	go run $(GITLEAKS) dir . --redact --no-banner

check: verify lint race vuln secrets build

bench:
	go test -mod=readonly -run '^$$' -bench . -benchmem ./...
