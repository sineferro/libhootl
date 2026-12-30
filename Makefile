# Local targets that mirror CI (.github/workflows). `make check` runs all but the fuzzing and e2e, and `make help` lists
# all targets.

SHELL    := bash
GO       ?= go
GOLANGCI ?= github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
FUZZTIME ?= 30s
CROSS_OS ?= linux darwin freebsd netbsd openbsd

.PHONY: test race e2e fuzz fmt lint cross check release-check help

## test: every test, those of the repository itself too
test:
	$(GO) test ./...

## race: the same as test, under the race detector
race:
	$(GO) test -race ./...

## e2e: the tests against ipmitool and against the QEMU of the directory LIBHOOTL_QEMU, which fail without them
e2e: export LIBHOOTL_E2E := required
e2e: export LIBHOOTL_QEMU := $(LIBHOOTL_QEMU)
e2e:
	$(GO) test -count=1 -timeout 10m ./net/rmcp/e2e ./qemu/e2e

## fuzz: run each fuzz target for FUZZTIME (default 30s); test runs only their seeds
fuzz:
	@failed=""; pkgs=$$($(GO) list ./...) || exit 1; for pkg in $$pkgs; do \
		list=$$($(GO) test -list '^Fuzz' $$pkg) || { echo "fuzz: cannot list $$pkg"; exit 1; }; \
		for target in $$(grep '^Fuzz' <<<"$$list" || true); do \
			echo "$$pkg $$target"; \
			$(GO) test -run '^$$' -fuzz "^$$target$$" -fuzztime $(FUZZTIME) $$pkg || failed="$$failed $$pkg.$$target"; \
		done; \
	done; \
	if [ -n "$$failed" ]; then echo "fuzz failures:$$failed"; exit 1; fi

## fmt: rewrite files with the configured formatters (gofmt)
fmt:
	$(GO) run $(GOLANGCI) fmt

## lint: gofmt, go mod tidy, go vet and golangci-lint (.golangci.yml)
lint:
	test -z "$$(gofmt -l .)"
	$(GO) mod tidy -diff
	$(GO) vet ./...
	$(GO) run $(GOLANGCI) run

## cross: every package builds and vets, tests included, on each unix of CROSS_OS
cross:
	@set -e; for os in $(CROSS_OS); do echo "cross: $$os"; export GOOS=$$os GOARCH=amd64; \
		$(GO) build ./...; $(GO) vet ./...; done

## check: all but the fuzzing and e2e
check: lint cross test race

## release-check: ask whether the tag VERSION=vX.Y.Z may be pushed. It pushes nothing. Needs gh
release-check: export VERSION := $(VERSION)
release-check:
	@no() { echo "release-check: $$*" >&2; exit 1; }; \
	n='(0|[1-9][0-9]*)'; \
	[[ $$VERSION =~ ^v[01]\.$$n\.$$n(-rc\.$$n)?$$ ]] || no "give VERSION=vX.Y.Z or vX.Y.Z-rc.N, below v2"; \
	changed=$$(git status --porcelain) || no "git status failed"; \
	[ -z "$$changed" ] || no "the tree is not clean"; \
	sha=$$(git rev-parse HEAD) || no "there is no commit"; \
	main=$$(git ls-remote origin refs/heads/main) || no "origin does not answer"; \
	[ "$${main%%[[:space:]]*}" = "$$sha" ] || no "$$sha is not the commit of main on origin"; \
	! git rev-parse -q --verify "refs/tags/$$VERSION" >/dev/null || no "there is a tag $$VERSION here already"; \
	tag=$$(git ls-remote origin "refs/tags/$$VERSION") || no "origin does not answer"; \
	[ -z "$$tag" ] || no "there is a tag $$VERSION on origin already"; \
	! grep -iE 'not (yet )?released|unreleased' README.md || no "README.md says that there is no release"; \
	! grep -E '^[[:space:]]*(replace|exclude)([[:space:]]|$$)' go.mod || no "go.mod replaces or excludes a module"; \
	$(GO) mod tidy -diff || no "go.mod is not tidy"; \
	for wf in check unit race build e2e; do \
		n=$$(gh run list --workflow "$$wf.yml" --commit "$$sha" --status success --json databaseId --jq length) || \
			no "gh cannot list the runs of $$wf"; \
		[ "$$n" -gt 0 ] || no "no run of $$wf has passed on $$sha"; \
	done; \
	echo "$$sha may be $$VERSION: git tag $$VERSION && git push origin refs/tags/$$VERSION"

## help: list targets
help:
	@grep -E '^## ' $(MAKEFILE_LIST) | sed 's/^## //'
