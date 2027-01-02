# What CI runs (.github/workflows), and more. `make check` runs all that CI does but e2e, and `make help` lists all targets.

SHELL    := bash
GO       ?= go
GOLANGCI ?= github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
FUZZTIME ?= 30s
CROSS_OS ?= linux darwin freebsd netbsd openbsd
# What reads files and descriptions of hardware also runs in a browser.
BROWSER  := ./clock ./encoding/... ./files/bounded ./files/wholefile ./files/yamlfile ./hwid ./ipmi/... ./net/rmcp ./net/wire \
	./pcie/pci ./redact/credential ./redact/replace ./redact/textform ./redfish ./redfish/dmtf
# COUNT=1 runs every test again. Without it, Go keeps the result of a test whose package and inputs have not changed.
COUNT    ?=
# tools/ is a module of its own, which ./... does not reach. Its go.work builds it with the library beside it.
TOOLS     = GOWORK=$(CURDIR)/tools/go.work $(GO) -C tools
TESTFLAGS = $(if $(COUNT),-count=$(COUNT))
# JSONDIR=<dir> also keeps each run's events as go test -json in that directory, for their times. Call keep ends the
# command of go test: $(call keep,NAME) writes <dir>/NAME.json and shows the text.
JSONDIR  ?=
# What make profile runs, and where it puts the CPU profiles. PROFILE_BENCH=./net/wire also profiles the benchmarks of those.
PROFILE       ?= ./...
PROFILE_BENCH ?=
PROFILEDIR    ?= local/profile
asjson    = $(if $(JSONDIR),-json)
keep      = $(if $(JSONDIR),| $(GO) run ./cmd/timings record $(JSONDIR)/$(1).json)

.PHONY: profile test test-action test-clock race e2e fuzz fmt lint cross archives check verdict release-check help

## test: every test, those of the repository itself and of tools/ too
test:
	set -o pipefail; $(GO) test $(asjson) $(TESTFLAGS) ./... $(call keep,test)
	set -o pipefail; $(TOOLS) test $(asjson) $(TESTFLAGS) ./... $(call keep,test-tools)

## test-action: actions/run-release, run as GitHub would run it. It needs Linux and node
test-action:
	scripts/test-run-release.sh

## test-clock: the tests of the clocks five times, also on one processor, where some faults of a clock show only
test-clock:
	$(GO) test -count=5 -cpu 1,2 ./clock/...

## race: the same as test, under the race detector
race:
	set -o pipefail; $(GO) test -race $(asjson) $(TESTFLAGS) ./... $(call keep,race)
	set -o pipefail; $(TOOLS) test -race $(asjson) $(TESTFLAGS) ./... $(call keep,race-tools)

# go test takes the profile of one package at a time. Each is named after its package, with __ for each slash.
## profile: a CPU profile of the tests of each package, and of the benchmarks of PROFILE_BENCH, into local/profile
profile:
	@mkdir -p $(PROFILEDIR)/tests $(PROFILEDIR)/benchmarks; \
	module=$$($(GO) list -m) || exit 1; failed=""; \
	take() { kind=$$1; pkg=$$2; shift 2; name=$${pkg#"$$module"}; name=$${name#/}; name=$${name:-$${module##*/}}; \
		$(GO) test -count=1 "$$@" -cpuprofile $(PROFILEDIR)/$$kind/$${name//\//__}.pb.gz -o $(PROFILEDIR)/test.bin $$pkg || \
			failed="$$failed $$pkg"; }; \
	tested=$$($(GO) list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' $(PROFILE)) || exit 1; \
	for pkg in $$tested; do take tests $$pkg; done; \
	if [ -n "$(PROFILE_BENCH)" ]; then \
		measured=$$($(GO) list $(PROFILE_BENCH)) || exit 1; \
		for pkg in $$measured; do take benchmarks $$pkg -run '^$$' -bench .; done; \
	fi; \
	if [ -n "$$failed" ]; then echo "profile: failed:$$failed"; exit 1; fi

## e2e: the tests against ipmitool, the programs of net-snmp and the QEMU of the directory LIBHOOTL_QEMU, which fail without them
e2e: export LIBHOOTL_E2E := required
e2e: export LIBHOOTL_QEMU := $(LIBHOOTL_QEMU)
e2e:
	$(GO) test -count=1 -timeout 10m ./net/rmcp/e2e ./net/snmp/e2e ./qemu/e2e

## fuzz: run each fuzz target for FUZZTIME (default 30s); test runs only their seeds
fuzz:
	@library() { $(GO) "$$@"; }; tools() { $(TOOLS) "$$@"; }; failed=""; for of in library tools; do \
		pkgs=$$($$of list ./...) || exit 1; for pkg in $$pkgs; do \
			list=$$($$of test -list '^Fuzz' $$pkg) || { echo "fuzz: cannot list $$pkg"; exit 1; }; \
			for target in $$(grep '^Fuzz' <<<"$$list" || true); do \
				echo "$$pkg $$target"; \
				$$of test -run '^$$' -fuzz "^$$target$$" -fuzztime $(FUZZTIME) $$pkg || failed="$$failed $$pkg.$$target"; \
			done; \
		done; \
	done; \
	if [ -n "$$failed" ]; then echo "fuzz failures:$$failed"; exit 1; fi

## fmt: rewrite files with the configured formatters (gofmt)
fmt:
	$(GO) run $(GOLANGCI) fmt
	$(TOOLS) run $(GOLANGCI) fmt

# go mod tidy does not know go.work, and so fails for tools/ while that needs what no release of the library has yet.
# release-check runs it.
## lint: gofmt, go mod tidy, go vet and golangci-lint (.golangci.yml)
lint:
	test -z "$$(gofmt -l .)"
	$(GO) mod tidy -diff
	$(GO) vet ./...
	$(GO) run $(GOLANGCI) run
	$(TOOLS) vet ./...
	$(TOOLS) run $(GOLANGCI) run

## cross: every package builds and vets, tests included, on each unix of CROSS_OS, and the packages BROWSER build for a browser
cross:
	@set -e; for os in $(CROSS_OS); do echo "cross: $$os"; export GOOS=$$os GOARCH=amd64; \
		$(GO) build ./...; $(GO) vet ./...; $(TOOLS) build ./...; $(TOOLS) vet ./...; done
	GOOS=js GOARCH=wasm $(GO) build $(BROWSER)

## archives: what a release of tools/ has, into local/archives, with the library beside it. It needs GNU tar
archives:
	scripts/build-tools.sh local/archives

## check: all that CI runs but e2e, with no test result from the cache
check: COUNT := 1
check: lint cross archives test test-action test-clock race
	@echo 'check: passed. CI also runs, and this did not:'
	@echo '  make e2e  needs a QEMU, ipmitool and net-snmp'
	@echo '  make profile  measures where the CPU time of the tests goes, and judges nothing'
	@echo '  actions/run-release, used in a job of GitHub, where make test-action has a stand-in for that'

## verdict: fail unless each word of RESULTS is success. The job "ci" judges the other jobs so
verdict:
	@[ -n "$$RESULTS" ] || { echo 'verdict: RESULTS is empty'; exit 1; }
	@for r in $$RESULTS; do [ "$$r" = success ] || { echo "a run ended $$r"; exit 1; }; done

## release-check: ask whether the tag VERSION=vX.Y.Z, or tools/vX.Y.Z, may be pushed. It pushes nothing. Needs gh
release-check: export VERSION := $(VERSION)
release-check:
	@no() { echo "release-check: $$*" >&2; exit 1; }; \
	n='(0|[1-9][0-9]*)'; \
	[[ $$VERSION =~ ^(tools/)?v[01]\.$$n\.$$n(-rc\.$$n)?$$ ]] || \
		no "give VERSION=vX.Y.Z or vX.Y.Z-rc.N, below v2, with tools/ before it for the tools"; \
	dir=.; [[ $$VERSION != tools/* ]] || dir=tools; \
	changed=$$(git status --porcelain) || no "git status failed"; \
	[ -z "$$changed" ] || no "the tree is not clean"; \
	sha=$$(git rev-parse HEAD) || no "there is no commit"; \
	main=$$(git ls-remote origin refs/heads/main) || no "origin does not answer"; \
	[ "$${main%%[[:space:]]*}" = "$$sha" ] || no "$$sha is not the commit of main on origin"; \
	! git rev-parse -q --verify "refs/tags/$$VERSION" >/dev/null || no "there is a tag $$VERSION here already"; \
	tag=$$(git ls-remote origin "refs/tags/$$VERSION") || no "origin does not answer"; \
	[ -z "$$tag" ] || no "there is a tag $$VERSION on origin already"; \
	! grep -iE 'not (yet )?released|unreleased' README.md || no "README.md says that there is no release"; \
	! grep -E '^[[:space:]]*(replace|exclude)([[:space:]]|$$)' $$dir/go.mod || no "$$dir/go.mod replaces or excludes a module"; \
	GOWORK=off $(GO) -C $$dir mod tidy -diff || no "$$dir/go.mod is not tidy, or names a library without what the tools need"; \
	[ $$dir = . ] || GOWORK=off $(GO) -C tools test ./... || no "the tools fail with the library that tools/go.mod names"; \
	n=$$(gh run list --workflow ci.yml --branch main --commit "$$sha" --status success --json databaseId --jq length) || \
		no "gh cannot list the runs of ci"; \
	[ "$$n" -gt 0 ] || no "ci has not passed on $$sha"; \
	echo "$$sha may be $$VERSION: git tag $$VERSION && git push origin refs/tags/$$VERSION"

## help: list targets
help:
	@grep -E '^## ' $(MAKEFILE_LIST) | sed 's/^## //'
