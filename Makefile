GO ?= $(shell command -v go 2> /dev/null)
BUN ?= bun
PYTHON ?= python3
CURL ?= $(shell command -v curl 2> /dev/null)
MM_DEBUG ?=
GOPATH ?= $(shell go env GOPATH)
GO_TEST_FLAGS ?= -race
GO_BUILD_FLAGS ?=
MM_UTILITIES_DIR ?= ../mattermost-utilities
DLV_DEBUG_PORT := 2346
DEFAULT_GOOS := $(shell go env GOOS)
DEFAULT_GOARCH := $(shell go env GOARCH)

export GO111MODULE=on

# We need to export GOBIN to allow it to be set
# for processes spawned from the Makefile
export GOBIN ?= $(PWD)/bin

# You can include assets this directory into the bundle. This can be e.g. used to include profile pictures.
ASSETS_DIR ?= assets

## Define the default target (make all)
.PHONY: default
default: all

# Verify environment, and define PLUGIN_ID, PLUGIN_VERSION, HAS_SERVER and HAS_WEBAPP as needed.
include build/setup.mk

BUN_REQUIRED := $(shell tr -d '\r\n' < .bun-version 2>/dev/null)
GO_REQUIRED := $(shell awk '/^go /{print $$2; exit}' go.mod 2>/dev/null)

.PHONY: check-go
check-go:
	@active=$$($(GO) env GOVERSION 2>/dev/null); \
	if [ "$$active" != "go$(GO_REQUIRED)" ]; then \
		echo "Go $(GO_REQUIRED) is required (go.mod); active Go is $${active:-not found}. Install Go $(GO_REQUIRED)." >&2; \
		exit 1; \
	fi

.PHONY: check-bun
check-bun:
	@if ! command -v "$(BUN)" >/dev/null 2>&1; then \
		echo "Bun $(BUN_REQUIRED) is required to build the webapp. Install it from https://bun.sh." >&2; \
		exit 1; \
	fi
	@active=$$($(BUN) --version 2>/dev/null); \
	if [ "$$active" != "$(BUN_REQUIRED)" ]; then \
		echo ".bun-version requires Bun $(BUN_REQUIRED); active Bun is $${active:-not found}. Install Bun $(BUN_REQUIRED) from https://bun.sh." >&2; \
		exit 1; \
	fi

BUNDLE_NAME ?= $(PLUGIN_ID)-$(PLUGIN_VERSION).tar.gz

# Include custom makefile, if present
ifneq ($(wildcard build/custom.mk),)
	include build/custom.mk
endif

ifneq ($(MM_DEBUG),)
	GO_BUILD_GCFLAGS = -gcflags "all=-N -l"
else
	GO_BUILD_GCFLAGS =
endif


# ====================================================================================
# Used for semver bumping
PROTECTED_BRANCH := master
APP_NAME    := $(shell basename -s .git `git config --get remote.origin.url`)
# Set DRY_RUN=1 to print the computed version without tagging or pushing
DRY_RUN ?=
# Check if current branch is protected
define check_protected_branch
	@current_branch=$$(git rev-parse --abbrev-ref HEAD); \
	if ! echo "$(PROTECTED_BRANCH)" | grep -wq "$$current_branch" && ! echo "$$current_branch" | grep -q "^release"; then \
		echo "Error: Tagging is only allowed from $(PROTECTED_BRANCH) or release branches. You are on $$current_branch branch."; \
		exit 1; \
	fi
endef
# Check if there are pending pulls
define check_pending_pulls
	@git fetch origin --tags || { echo "Error: Failed to fetch branches and tags from origin"; exit 1; }; \
	current_branch=$$(git rev-parse --abbrev-ref HEAD); \
	if [ "$$(git rev-parse HEAD)" != "$$(git rev-parse origin/$$current_branch)" ]; then \
		echo "Error: Your branch is not up to date with upstream. Please pull the latest changes before performing a release"; \
		exit 1; \
	fi
endef
# Compute the next version after fetching, then prompt, tag and push it.
# $(1) is the build/next-version.sh bump kind, $(2) the label used in messages.
define bump_version
	$(call check_protected_branch)
	$(call check_pending_pulls)
	@set -e; \
	version=$$(./build/next-version.sh $(1)); \
	if [ -n "$(DRY_RUN)" ]; then \
		echo "[dry run] Would tag and push $$version"; \
		exit 0; \
	fi; \
	read -p "About to bump $(APP_NAME) to version $${version#v}, approve? (y/n) " userinput; \
	if [ "$$userinput" != "y" ]; then \
		echo "Bump aborted."; \
		exit 1; \
	fi; \
	echo "Bumping $(APP_NAME) to $(2) version $${version#v}"; \
	git tag -s -a "$$version" -m "Bumping $(APP_NAME) to $(2) version $${version#v}"; \
	git push origin "$$version" || { git tag -d "$$version"; exit 1; }; \
	echo "Bumped $(APP_NAME) to $(2) version $${version#v}"
endef
# ====================================================================================

.PHONY: patch minor major patch-rc minor-rc major-rc

patch: ## to bump patch version (semver)
	$(call bump_version,patch,Patch)

minor: ## to bump minor version (semver)
	$(call bump_version,minor,Minor)

major: ## to bump major version (semver)
	$(call bump_version,major,Major)

patch-rc: ## to bump patch release candidate version (semver)
	$(call bump_version,patch-rc,Patch RC)

minor-rc: ## to bump minor release candidate version (semver)
	$(call bump_version,minor-rc,Minor RC)

major-rc: ## to bump major release candidate version (semver)
	$(call bump_version,major-rc,Major RC)

## Checks the code style, tests, builds and bundles the plugin.
.PHONY: all
all: check-style test dist

## Runs style checks and tests.
.PHONY: check
check: check-style test

## Ensures the plugin manifest is valid
.PHONY: manifest-check
manifest-check: check-go
	./build/bin/manifest check

## Propagates plugin manifest information into the server/ and webapp/ folders.
.PHONY: apply
apply: check-go
	./build/bin/manifest apply

## Install go tools
install-go-tools:
	@echo Installing go tools
	$(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
	$(GO) install gotest.tools/gotestsum@v1.13.0

## Runs eslint and golangci-lint
.PHONY: check-style
check-style: check-go check-bun manifest-check apply webapp/node_modules install-go-tools
	@echo Checking for style guide compliance

ifneq ($(HAS_WEBAPP),)
	cd webapp && $(BUN) run lint
	cd webapp && $(BUN) run check-types
endif

# It's highly recommended to run go-vet first
# to find potential compile errors that could introduce
# weird reports at golangci-lint step
ifneq ($(HAS_SERVER),)
	@echo Running golangci-lint
	$(GO) vet ./...
	$(GOBIN)/golangci-lint run ./...
endif

## Builds the server, if it exists, for all supported architectures, unless MM_SERVICESETTINGS_ENABLEDEVELOPER is set.
.PHONY: server
server: check-go
ifneq ($(HAS_SERVER),)
ifneq ($(MM_DEBUG),)
	$(info DEBUG mode is on; to disable, unset MM_DEBUG)
endif
	rm -rf server/dist;
	mkdir -p server/dist;
ifneq ($(MM_SERVICESETTINGS_ENABLEDEVELOPER),)
	@echo Building plugin only for $(DEFAULT_GOOS)-$(DEFAULT_GOARCH) because MM_SERVICESETTINGS_ENABLEDEVELOPER is enabled
	cd server && env CGO_ENABLED=0 GOOS=$(DEFAULT_GOOS) GOARCH=$(DEFAULT_GOARCH) $(GO) build $(GO_BUILD_FLAGS) $(GO_BUILD_GCFLAGS) -trimpath -buildvcs=false -o dist/plugin-$(DEFAULT_GOOS)-$(DEFAULT_GOARCH);
else
	cd server && env CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build $(GO_BUILD_FLAGS) $(GO_BUILD_GCFLAGS) -trimpath -buildvcs=false -o dist/plugin-linux-amd64;
	cd server && env CGO_ENABLED=0 GOOS=linux GOARCH=arm64 $(GO) build $(GO_BUILD_FLAGS) $(GO_BUILD_GCFLAGS) -trimpath -buildvcs=false -o dist/plugin-linux-arm64;
	cd server && env CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 $(GO) build $(GO_BUILD_FLAGS) $(GO_BUILD_GCFLAGS) -trimpath -buildvcs=false -o dist/plugin-darwin-amd64;
	cd server && env CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 $(GO) build $(GO_BUILD_FLAGS) $(GO_BUILD_GCFLAGS) -trimpath -buildvcs=false -o dist/plugin-darwin-arm64;
	cd server && env CGO_ENABLED=0 GOOS=windows GOARCH=amd64 $(GO) build $(GO_BUILD_FLAGS) $(GO_BUILD_GCFLAGS) -trimpath -buildvcs=false -o dist/plugin-windows-amd64.exe;
endif
endif

## Ensures Bun dependencies are installed without having to run this all the time.
webapp/node_modules: webapp/package.json webapp/bun.lock .bun-version | check-bun
ifneq ($(HAS_WEBAPP),)
	cd webapp && $(BUN) install --frozen-lockfile
	touch $@
endif

## Builds the webapp, if it exists.
ifneq ($(HAS_WEBAPP),)
WEBAPP_SOURCES := $(shell find webapp/src -type f 2>/dev/null) $(wildcard webapp/package.json webapp/bun.lock webapp/webpack.config.js webapp/tsconfig.json webapp/babel.config.js)

webapp/dist/main.js: $(WEBAPP_SOURCES) | check-bun webapp/node_modules
ifeq ($(MM_DEBUG),)
	cd webapp && $(BUN) run build;
else
	cd webapp && $(BUN) run debug;
endif

.PHONY: webapp
webapp: webapp/dist/main.js
endif

## Generates a tar bundle of the plugin for install.
.PHONY: bundle
ifneq ($(HAS_WEBAPP),)
bundle: webapp/dist/main.js
endif
bundle:
	rm -rf dist/
	mkdir -p dist/$(PLUGIN_ID)
	./build/bin/manifest dist
ifneq ($(wildcard $(ASSETS_DIR)/.),)
	cp -r $(ASSETS_DIR) dist/$(PLUGIN_ID)/
endif
ifneq ($(HAS_PUBLIC),)
	cp -r public dist/$(PLUGIN_ID)/
endif
ifneq ($(HAS_SERVER),)
	mkdir -p dist/$(PLUGIN_ID)/server
	cp -r server/dist dist/$(PLUGIN_ID)/server/
endif
ifneq ($(HAS_WEBAPP),)
	mkdir -p dist/$(PLUGIN_ID)/webapp
	cp -r webapp/dist dist/$(PLUGIN_ID)/webapp/
endif
	$(PYTHON) build/reproducible-tar.py dist $(PLUGIN_ID) dist/$(BUNDLE_NAME)

	@echo plugin built at: dist/$(BUNDLE_NAME)

## Builds and bundles the plugin.
.PHONY: dist
dist: apply server webapp bundle

## Builds and installs the plugin to a server.
.PHONY: deploy
deploy: dist
	./build/bin/pluginctl deploy $(PLUGIN_ID) dist/$(BUNDLE_NAME)

## Builds and installs the plugin to a server, updating the webapp automatically when changed.
.PHONY: watch
watch: check-go check-bun apply webapp/node_modules server webapp bundle
ifeq ($(MM_DEBUG),)
	cd webapp && $(BUN) run build:watch
else
	cd webapp && $(BUN) run debug:watch
endif

## Installs a previous built plugin with updated webpack assets to a server.
.PHONY: deploy-from-watch
deploy-from-watch: bundle
	./build/bin/pluginctl deploy $(PLUGIN_ID) dist/$(BUNDLE_NAME)

## Setup dlv for attaching, identifying the plugin PID for other targets.
.PHONY: setup-attach
setup-attach:
	$(eval PLUGIN_PID := $(shell ps aux | grep "plugins/${PLUGIN_ID}" | grep -v "grep" | awk -F " " '{print $$2}'))
	$(eval NUM_PID := $(shell echo -n ${PLUGIN_PID} | wc -w))

	@if [ ${NUM_PID} -gt 2 ]; then \
		echo "** There is more than 1 plugin process running. Run 'make kill reset' to restart just one."; \
		exit 1; \
	fi

## Check if setup-attach succeeded.
.PHONY: check-attach
check-attach:
	@if [ -z ${PLUGIN_PID} ]; then \
		echo "Could not find plugin PID; the plugin is not running. Exiting."; \
		exit 1; \
	else \
		echo "Located Plugin running with PID: ${PLUGIN_PID}"; \
	fi

## Attach dlv to an existing plugin instance.
.PHONY: attach
attach: setup-attach check-attach
	dlv attach ${PLUGIN_PID}

## Attach dlv to an existing plugin instance, exposing a headless instance on $DLV_DEBUG_PORT.
.PHONY: attach-headless
attach-headless: setup-attach check-attach
	dlv attach ${PLUGIN_PID} --listen :$(DLV_DEBUG_PORT) --headless=true --api-version=2 --accept-multiclient

## Detach dlv from an existing plugin instance, if previously attached.
.PHONY: detach
detach: setup-attach
	@DELVE_PID=$(shell ps aux | grep "dlv attach ${PLUGIN_PID}" | grep -v "grep" | awk -F " " '{print $$2}') && \
	if [ "$$DELVE_PID" -gt 0 ] > /dev/null 2>&1 ; then \
		echo "Located existing delve process running with PID: $$DELVE_PID. Killing." ; \
		kill -9 $$DELVE_PID ; \
	fi

## Runs release script tests without modifying the built plugin bundle.
.PHONY: test-scripts
test-scripts:
	./build/next-version_test.sh

## Runs server, build-tool and webapp unit tests without touching dist/.
## Explicit package paths keep Go from scanning webapp/node_modules.
.PHONY: test
test: check-go check-bun install-go-tools test-scripts
ifneq ($(HAS_SERVER),)
	$(GOBIN)/gotestsum -- -v ./server/... ./build/...
endif
ifneq ($(HAS_WEBAPP),)
	cd webapp && $(BUN) run test;
endif

## Runs the same unit tests with CI-friendly test output without touching dist/.
.PHONY: test-ci
test-ci: check-go check-bun install-go-tools test-scripts
ifneq ($(HAS_SERVER),)
	$(GOBIN)/gotestsum --format standard-verbose --junitfile report.xml -- ./server/... ./build/...
endif
ifneq ($(HAS_WEBAPP),)
	cd webapp && $(BUN) run test-ci;
endif

## Creates a coverage report for the server code.
.PHONY: coverage
coverage: apply webapp/node_modules
ifneq ($(HAS_SERVER),)
	$(GO) test $(GO_TEST_FLAGS) -coverprofile=server/coverage.txt ./server/...
	$(GO) tool cover -html=server/coverage.txt
endif

## Measures Go statement coverage, prints the report and enforces the threshold.
.PHONY: server-coverage
server-coverage: check-go apply install-go-tools test-scripts
ifneq ($(HAS_SERVER),)
	$(GO) test $(GO_TEST_FLAGS) -covermode=atomic -coverprofile=server/coverage.out ./server/ ./server/api ./server/command ./server/meeting ./server/google ./server/secrets ./server/store/kvstore
	$(GO) tool cover -func=server/coverage.out
	GO="$(GO)" ./build/check-coverage.sh server/coverage.out 85
endif

## Runs the webapp tests with coverage and enforces the Jest coverage thresholds.
.PHONY: webapp-coverage
webapp-coverage: check-go apply check-bun webapp/node_modules
ifneq ($(HAS_WEBAPP),)
	cd webapp && $(BUN) run coverage
endif

## Runs Go and webapp tests with coverage reports and thresholds.
.PHONY: test-coverage
test-coverage: server-coverage webapp-coverage

## Extract strings for translation from the source code.
.PHONY: i18n-extract
i18n-extract: check-bun
ifneq ($(HAS_WEBAPP),)
ifeq ($(HAS_MM_UTILITIES),)
	@echo "You must clone github.com/mattermost/mattermost-utilities repo in .. to use this command"
else
	cd $(MM_UTILITIES_DIR) && $(BUN) install && $(BUN) run babel && $(BUN) mmjstool/build/index.js i18n extract-webapp --webapp-dir $(PWD)/webapp
endif
endif

## Disable the plugin.
.PHONY: disable
disable: detach
	./build/bin/pluginctl disable $(PLUGIN_ID)

## Enable the plugin.
.PHONY: enable
enable:
	./build/bin/pluginctl enable $(PLUGIN_ID)

## Reset the plugin, effectively disabling and re-enabling it on the server.
.PHONY: reset
reset: detach
	./build/bin/pluginctl reset $(PLUGIN_ID)

## Kill all instances of the plugin, detaching any existing dlv instance.
.PHONY: kill
kill: detach
	$(eval PLUGIN_PID := $(shell ps aux | grep "plugins/${PLUGIN_ID}" | grep -v "grep" | awk -F " " '{print $$2}'))

	@for PID in ${PLUGIN_PID}; do \
		echo "Killing plugin pid $$PID"; \
		kill -9 $$PID; \
	done; \

## Clean removes all build artifacts.
.PHONY: clean
clean:
	rm -fr dist/
ifneq ($(HAS_SERVER),)
	rm -fr server/coverage.txt
	rm -fr server/coverage.out
	rm -fr server/coverage
	rm -fr server/dist
endif
ifneq ($(HAS_WEBAPP),)
	rm -fr webapp/coverage
	rm -fr webapp/junit.xml
	rm -fr webapp/dist
	rm -fr webapp/node_modules
endif
	rm -fr build/bin/

.PHONY: logs
logs:
	./build/bin/pluginctl logs $(PLUGIN_ID)

.PHONY: logs-watch
logs-watch:
	./build/bin/pluginctl logs-watch $(PLUGIN_ID)

# Help documentation à la https://marmelab.com/blog/2016/02/29/auto-documented-makefile.html
help:
	@cat Makefile build/*.mk | grep -v '\.PHONY' |  grep -v '\help:' | grep -B1 -E '^[a-zA-Z0-9_.-]+:.*' | sed -e "s/:.*//" | sed -e "s/^## //" |  grep -v '\-\-' | sed '1!G;h;$$!d' | awk 'NR%2{printf "\033[36m%-30s\033[0m",$$0;next;}1' | sort

mock: check-go
ifneq ($(HAS_SERVER),)
	go install go.uber.org/mock/mockgen@v0.6.0
	$(GOBIN)/mockgen -destination=server/command/mocks/mock_commands.go -package=mocks github.com/devgears-pro/mattermost-plugin-google-meet/server/command Command
	$(GOBIN)/mockgen -destination=server/store/kvstore/mocks/mock_kvstore.go -package=mocks github.com/devgears-pro/mattermost-plugin-google-meet/server/store/kvstore KVStore
endif
