BINARY := blobhound
include go.mk

.PHONY: coverage bundle release cli-test test-install test-release-notes demo fuzz integration interop
BLOBHOUND_TEST_API_DIR ?= ../api

# Measure the packages linked into the CLI. Test fixtures are separate.
coverage:
	@mkdir -p dist
	@packages=$$(go list -mod=readonly -deps -f '{{if and .Module .Module.Main}}{{.ImportPath}}{{end}}' .) && \
		go test -mod=readonly -coverprofile=dist/coverage.out $$packages
	@awk -f scripts/coverage.awk dist/coverage.out

bundle:
	bash scripts/bundle.sh

release: verify build
	@mkdir -p dist
	bash scripts/release.sh

cli-test:
	go test -mod=readonly -c -o dist/cli.test ./internal/e2e

test-install: bundle cli-test
	bash scripts/test-install.sh

check: test-release-notes

test-release-notes:
	bash scripts/test-release-notes.sh

demo: build cli-test
	BLOBHOUND_RUN_E2E=1 ./dist/cli.test -test.v -test.run '^TestCLIRoundTrip$$'

fuzz:
	go test -mod=readonly -run '^$$' -fuzz '^FuzzIdentity$$' -fuzztime=$(FUZZTIME) ./internal/vault
	go test -mod=readonly -run '^$$' -fuzz '^FuzzEndpoint$$' -fuzztime=$(FUZZTIME) ./internal/client

integration: build cli-test
	@test -n "$$BLOBHOUND_TEST_URL" || (echo 'Set BLOBHOUND_TEST_URL to a dedicated test endpoint'; exit 1)
	BLOBHOUND_RUN_INTEGRATION=1 go test -mod=readonly -count=1 -v -run '^TestExternalAPI$$' ./internal/client
	BLOBHOUND_RUN_INTEGRATION=1 ./dist/cli.test -test.v -test.run '^TestExternalCLI$$'

interop:
	$(MAKE) -C "$(BLOBHOUND_TEST_API_DIR)" interop BLOBHOUND_TEST_CLI_DIR="$(CURDIR)"
