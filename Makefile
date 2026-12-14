# bqui build/test loop. Everything is pure Go (CGO_ENABLED=0) and cross-compiles from Linux.

VERSION   ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS   := -s -w -X main.version=$(VERSION)
DIST      := dist

# Test Mac (Apple M4, arm64, the shipping architecture), reached over SSH.
# The vm-* targets run here; the names are kept from the old QEMU VM.
# Override on the command line as needed.
# VM_MINI is the Mini itself and the queue's DEFAULT_HOST: its lock is the
# plain VM_LOCK file, and the queue never restarts or cleans it, whatever
# VM_HOST says. VM_HOST is where the direct targets run (vm-run,
# vm-deploy, vm-screen-locked, vm-profile-locked); queued jobs get theirs
# from the queue.
VM_MINI   ?= owl@mac.home.arpa
VM_HOST   ?= $(VM_MINI)
VM_PORT   ?= 22
VM_ARCH   ?= arm64
# Each linked git worktree deploys to its own VM folder (bqui-dev-<dir>);
# the main checkout keeps bqui-dev.
GIT_DIR_ABS := $(shell git rev-parse --absolute-git-dir 2>/dev/null)
GIT_COMMON  := $(abspath $(shell git rev-parse --git-common-dir 2>/dev/null))
VM_DIR    ?= bqui-dev$(if $(filter-out $(GIT_COMMON),$(GIT_DIR_ABS)),-$(notdir $(CURDIR)))
# Host-side lock shared by all worktrees: smoke and screen runs take the
# whole test Mac (timing limits, pkill, full-screen capture), so they run one at a time.
VM_LOCK   := $(or $(GIT_COMMON),$(CURDIR))/bqui-vm.lock
# Test Macs (slots) the vm-* jobs may use, as ssh destinations. Name the
# Mini as VM_MINI does: the queue refuses a slot that probes as bare
# metal under another name, which would have a second lock file. All
# jobs, from every worktree, wait in one FIFO queue and each runs on the
# first free slot that fits it (tools/vmslot.sh, tools/vmqueue), which checks
# and repairs the slot first. Extra slots are macOS guests on the Mini,
# set from the environment, for example
# VM_SLOTS='owl@mac.home.arpa bqui-vm1 bqui-vm26' (bqui-vm1 runs macOS 27,
# bqui-vm26 macOS 26: see tools/vmguest.sh). VM_NEED restricts a job:
# mini (the Mini itself, e.g. Apple Intelligence), macos26, or a host. A
# single-host VM_SLOTS also works but pins the job. make vm-queue shows
# the slots, the queue and the queue's last automatic actions.
VM_SLOTS  ?= $(VM_HOST)
VM_NEED   ?=
SSH       := ssh -p $(VM_PORT) -o BatchMode=yes $(VM_HOST)

# Recipes delete paths under DIST (here) and VM_DIR (the VM home), and both
# can be overridden on the command line. Refuse a value that would point
# those deletions elsewhere, or spell a folder two ways so that a check by
# name misses it (vm-clean's bqui-dev): empty, absolute, ~, ., .., with
# spaces, a $ (the remote shell would expand it), a single quote (the
# recipes quote with it), a leading ./ or a trailing / or /.
check_rel = $(if $(or $(filter-out 1,$(words $(1))),$(filter /% ~% . ./% %/ %/.,$(1)),$(findstring ..,$(1)),$(findstring $$,$(1)),$(findstring ',$(1))),\
	$(error $(2) must be a plain relative path (no '..', '$$', quote, leading './' or trailing '/'), got '$(1)'))
# check_under refuses a folder outside DIST: XTEST and VMTEST are deleted
# whole.
check_under = $(if $(filter $(DIST)/%,$(1)),,$(error $(2) must be a folder under $(DIST)/, got '$(1)'))
$(call check_rel,$(DIST),DIST)
$(call check_rel,$(VM_DIR),VM_DIR)

export CGO_ENABLED := 0

# Build the GoogleSQL analyzer (googlesqlwasm2go) from its pure-Go sources
# instead of its shipped assembly: smaller and faster, see
# tools/puregomod. Every target that builds or tests what ships passes it.
PUREGO_DIR := $(DIST)/puregomod
PUREGO     := -modfile=$(PUREGO_DIR)/go.mod

.PHONY: all test vet lint update-assets app-icon build-linux vm-deploy vm-run vm-smoke vm-smoke-quick vm-smoke-only vm-smoke-locked vm-restore vm-restore-locked vm-screen vm-screen-locked vm-profile vm-profile-locked vm-test vm-test-one vm-test-all vm-test-bin vm-queue vm-clean vm-clean-locked test-build puregomod clean

all: test build-darwin-arm64 build-darwin-amd64

test: puregomod
	go test $(PUREGO) ./...

vet: puregomod
	go vet $(PUREGO) ./...
	GOOS=darwin GOARCH=arm64 go vet $(PUREGO) ./...
	GOOS=darwin GOARCH=amd64 go vet $(PUREGO) ./...

# golangci-lint invokes go/packages in a mode that rejects GOFLAGS=-modfile
# ("build flag -modfile only valid when using modules"), so it lints against
# go.mod while depending on puregomod to keep dist/puregomod fresh alongside vet.
lint: puregomod
	golangci-lint run ./...
	GOOS=darwin GOARCH=arm64 golangci-lint run ./...
	GOOS=darwin GOARCH=amd64 golangci-lint run ./...

# Packages with tests whose darwin file set differs from Linux (darwin-only
# code or tests). Running and cross-linking only these avoids repeating the
# ~35 pure-Go packages that `make test` already covers on Linux.
DARWIN_TEST_PKGS = { \
	GOOS=linux go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}} {{.GoFiles}} {{.TestGoFiles}} {{.XTestGoFiles}}{{end}}' ./...; \
	GOOS=darwin go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}} {{.GoFiles}} {{.TestGoFiles}} {{.XTestGoFiles}}{{end}}' ./...; \
} | sed '/^$$/d' | sort | uniq -u | awk '{print $$1}' | sort -u

# All packages that have at least one test file on darwin (for vm-test-all).
ALL_TEST_PKGS = GOOS=darwin go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./... | sed '/^$$/d'

# Link every darwin-bearing package's test binary for both arches, and the
# arm64 commands. vet type-checks darwin code but never links it, so a bad
# go:linkname or a missing symbol would only show up on macOS.
XTEST := $(DIST)/xtest
$(call check_rel,$(XTEST),XTEST)
$(call check_under,$(XTEST),XTEST)
test-build: puregomod
	rm -rf -- '$(XTEST)'
	pkgs="$$($(DARWIN_TEST_PKGS))"; \
	for a in arm64 amd64; do \
		mkdir -p $(XTEST)/$$a; \
		for p in $$pkgs; do \
			GOOS=darwin GOARCH=$$a go test -c $(PUREGO) -o $(XTEST)/$$a/$$(echo $$p | tr / _).test $$p || exit 1; \
		done; \
	done
	GOOS=darwin GOARCH=arm64 go build $(PUREGO) -o $(XTEST)/arm64/ ./cmd/...

build-linux: puregomod
	go build $(PUREGO) -o $(DIST)/linux/ ./cmd/...

# Maintainer-only: download the pinned Monaco and font releases directly
# (npm, GitHub), verify their digests and rewrite the vendored files under
# internal/editor/web. Never run by builds or CI; review and commit the result.
# An asset whose stamp already names its pinned release is not downloaded,
# and its files must match tools/fetchassets/vendored.sha256; FORCE=1
# downloads every release again and records its files.
update-assets:
	go run ./tools/fetchassets -web internal/editor/web$(if $(FORCE), -force)

# Maintainer-only: render the 32 and 64 px Retina slots from the 1024 px
# app icon masters that internal/appicon packs into AppIcon.icns, and record
# the masters' digests (internal/appicon's tests fail when a master changes
# without a re-render). Needs ImageMagick (magick) and oxipng. Builds and CI
# only read the committed PNGs.
APPICON := internal/appicon
OXIPNG  ?= oxipng
ICON    ?= default
app-icon:
	tmp=$$(mktemp -d) && trap 'rm -rf "$$tmp"' EXIT && \
	for s in 32 64; do \
		magick $(APPICON)/full-1024.png -filter Lanczos -resize $${s}x$${s} $$tmp/small-$$s.png || exit 1; \
		magick $(APPICON)/christmas-1024.png -filter Lanczos -resize $${s}x$${s} $$tmp/christmas-$$s.png || exit 1; \
	done && \
	for f in small-32 small-64 christmas-32 christmas-64; do \
		$(OXIPNG) -o 4 --strip safe -q --out $(APPICON)/$$f.png $$tmp/$$f.png || exit 1; \
	done && \
	cd $(APPICON) && sha256sum full-1024.png christmas-1024.png > SOURCES.sha256

build-darwin-%: puregomod FORCE
	GOOS=darwin GOARCH=$* go build -trimpath $(PUREGO) -ldflags '$(LDFLAGS)' -o $(DIST)/darwin-$*/bqui ./cmd/bqui

bundle-%: build-darwin-%
	go run ./tools/bundle -bin $(DIST)/darwin-$*/bqui -o $(DIST)/darwin-$*/bqui.app -version $(VERSION:v%=%) -icon $(ICON)

# Release zip: the ad-hoc signed bundle (Go signs darwin/arm64 binaries).
release-%: build-darwin-%
	go run ./tools/bundle -bin $(DIST)/darwin-$*/bqui -o $(DIST)/darwin-$*/bqui.app -version $(VERSION:v%=%) -icon $(ICON) \
		-zip $(DIST)/bqui-$(VERSION)-darwin-$*.zip

# Copy the VM_ARCH bundle to the test Mac. VM_DIR is one fixed folder per
# worktree on each test Mac, reused by every run, so rsync sends only the
# files that changed (the Monaco assets stay put; an unchanged binary costs
# a checksum pass) and drops files the bundle no longer has. rsync writes
# each changed file under a new name and renames it into place, so macOS
# never sees a signed binary modified in place. Without a local rsync the
# bundle is copied whole with scp, as before. make vm-clean removes VM_DIR.
VM_RSYNC = rsync -a --delete -e 'ssh -p $(VM_PORT) -o BatchMode=yes' --rsync-path='mkdir -p $(VM_DIR) && rsync'
VM_COPY = if command -v rsync > /dev/null; then \
		$(VM_RSYNC) $(DIST)/darwin-$(VM_ARCH)/bqui.app/ $(VM_HOST):$(VM_DIR)/bqui.app/; \
	else \
		$(SSH) 'mkdir -p $(VM_DIR) && rm -rf -- "$(VM_DIR)/bqui.app"' && \
		scp -q -P $(VM_PORT) -r $(DIST)/darwin-$(VM_ARCH)/bqui.app $(VM_HOST):$(VM_DIR)/; \
	fi
vm-deploy: bundle-$(VM_ARCH)
	$(VM_COPY)

# Run make targets $(1) as a queued job on the first free test Mac in
# VM_SLOTS with VM_SLOT_DISK MB free (the bundle and a run's output fit
# in 1 GiB). A job that runs past VM_JOB_TIMEOUT is ended, with its
# processes in VM_DIR on the slot.
VM_SLOT_DISK   ?= 1024
VM_JOB_TIMEOUT ?= 1h
VM_QUEUE_FLAGS = --remote-dir '$(VM_DIR)' --timeout '$(VM_JOB_TIMEOUT)' $(if $(VM_NEED),--need '$(VM_NEED)')
VM_SLOT_RUN = tools/vmslot.sh $(VM_QUEUE_FLAGS) --disk $(VM_SLOT_DISK) '$(VM_LOCK)' '$(VM_MINI)' $(VM_SLOTS) -- $(MAKE) --no-print-directory $(1)

# Print what runs on each test Mac, the queue and its last automatic
# actions (restarts, clean-ups, stuck jobs ended).
vm-queue:
	@tools/vmslot.sh --status '$(VM_LOCK)' '$(VM_MINI)' $(VM_SLOTS)

# Launch the app in the VM's GUI session.
vm-run: vm-deploy
	$(SSH) 'open -n $(VM_DIR)/bqui.app'

# Run the offscreen smoke test in the VM and fetch screenshots + report.
# vm-smoke runs every flow: for a finished feature and before a merge.
vm-smoke: bundle-$(VM_ARCH)
	$(call VM_SLOT_RUN,vm-smoke-locked)

# vm-smoke-quick leaves out the flows marked slow in
# internal/smoke/steps_darwin.go, for runs while a feature is in progress.
# FLOWS=compose,undo adds those flows back; the report lists the others
# as skipped.
comma := ,
vm-smoke-quick:
	$(MAKE) --no-print-directory vm-smoke VM_SMOKE_ENV='$(VM_SMOKE_ENV) BQUI_SMOKE=quick$(if $(FLOWS),$(comma)$(FLOWS))'

# vm-smoke-only runs just the flows FLOWS names (required), plus the
# earlier flows they need (the after(...) lists in
# internal/smoke/steps_darwin.go), in registry order: the smallest run
# for a feature in progress. The report's run field says only,<FLOWS>
# and lists every other flow as skipped. It never stands in for
# vm-smoke-quick or vm-smoke.
vm-smoke-only:
	$(if $(strip $(FLOWS)),,$(error vm-smoke-only needs FLOWS=<flow>[,<flow>…]; the flows are in internal/smoke/steps_darwin.go))
	$(MAKE) --no-print-directory vm-smoke VM_SMOKE_ENV='$(VM_SMOKE_ENV) BQUI_SMOKE=only$(comma)$(FLOWS)'

# AppKit reports table reentrancy through os_log; the log file only holds
# what reaches stderr. VM_TABLE_LOG (run in the VM after the app exits,
# with $$t0 set to the launch time) appends this bundle's warnings from
# the unified log to log file $(1), after a pause for late entries, and
# sets rc=1 if the query fails. VM_TABLE_CHECK sets rc=1 when $(1) holds
# such a warning (from either source) or a Go detector stack.
VM_TABLE_WARNING := performed a reentrant operation
VM_TABLE_LOG = sleep 2; /usr/bin/log show --style compact --start "$$t0" \
	--predicate "processImagePath CONTAINS \"/$(VM_DIR)/bqui.app/\" AND eventMessage CONTAINS \"$(VM_TABLE_WARNING)\"" \
	> $(1).unified || { echo "FAIL: log show could not read the unified log"; rc=1; }; \
	grep "$(VM_TABLE_WARNING)" $(1).unified >> $(1)
VM_TABLE_CHECK = n=$$(grep -c -e "$(VM_TABLE_WARNING)" -e "inside a delegate callback" $(1)); \
	if [ "$$n" -gt 0 ]; then echo "FAIL: $$n table delegate reentrancy reports (AppKit warnings, Go stacks) in $(1)"; rc=1; fi

# Per-slot artifact directories, so runs on different slots from one
# checkout never overwrite each other's fetched reports, even when each
# run names a single slot (two single-slot runs at once once shared
# dist/smoke-vm and one was judged by the other's report).
VM_SLOT_TAG    := $(shell printf '%s' '$(VM_HOST)' | tr -c 'A-Za-z0-9._-' _)
VM_SMOKE_OUT   ?= $(DIST)/smoke-vm-$(VM_SLOT_TAG)
VM_RESTORE_OUT ?= $(DIST)/restore-vm-$(VM_SLOT_TAG)
$(call check_rel,$(VM_SMOKE_OUT),VM_SMOKE_OUT)
$(call check_rel,$(VM_RESTORE_OUT),VM_RESTORE_OUT)

# Remote macOS hosts lack GNU timeout; guard open -W with a shell watchdog
# that kills only this VM_DIR's bqui instance if it exceeds $(1) seconds:
# the processes whose command starts with ~/$(VM_DIR)/bqui.app's
# executable folder, matched as a fixed string. On bare metal (the Mini)
# ~/bqui-dev holds the user's own builds, so its apps are left running.
# The text goes inside the ssh command's single quotes: no single quotes.
VM_OPEN_TIMEOUT    ?= 900
VM_PROFILE_TIMEOUT ?= 1800
VM_OPEN_KILL = if [ "$(VM_DIR)" = bqui-dev ] && [ "$$(sysctl -n kern.hv_vmm_present 2>/dev/null || echo 0)" = 0 ]; then \
		echo "apps of ~/bqui-dev on the Mini left running: that folder holds builds of the user" >&2; \
	else \
		ps -axww -o pid=,command= | awk -v p="$$HOME/$(VM_DIR)/bqui.app/Contents/MacOS/" \
			"{pid = \$$1; sub(/^[ \t]*[0-9]+[ \t]+/, \"\"); if (index(\$$0, p) == 1) print pid}" | \
			xargs kill 2>/dev/null || true; \
	fi
VM_OPEN_RUN = rm -f -- "$(VM_DIR)/.timedout"; $(2) & open_pid=$$!; \
	( trap "kill \$$sp 2>/dev/null; exit 0" TERM INT; sleep $(1) & sp=$$!; wait $$sp || exit 0; \
		touch "$(VM_DIR)/.timedout"; echo "FAIL: remote open -W timed out after $(1)s" >&2; \
		$(VM_OPEN_KILL); \
		kill $$open_pid 2>/dev/null || true ) & wd_pid=$$!; \
	wait $$open_pid; open_rc=$$?; kill $$wd_pid 2>/dev/null || true; wait $$wd_pid 2>/dev/null || true; \
	if [ -f "$(VM_DIR)/.timedout" ]; then open_rc=1; fi

# The app's exit status never reaches us (open -W returns 0), so the
# fetched report decides. Artifacts are fetched even when a check fails.
# VM_SMOKE_ENV sets environment variables for the smoke run, for example
# VM_SMOKE_ENV=NSZombieEnabled=YES to catch messages to freed objects.
VM_SMOKE_ENV ?=
# VM_OBJC_CHECK=1 (the default) runs vm-smoke and vm-restore with
# BQUI_OBJC_CHECK_ARGS=1, so a message whose arguments purego would place
# where an arm64 callee does not read them panics naming the selector
# (internal/objc/argshape_darwin.go). It is set apart
# from VM_SMOKE_ENV, which a VM_SMOKE_ENV of one's own would replace;
# VM_OBJC_CHECK=0 turns it off.
VM_OBJC_CHECK ?= 1
ifeq (,$(if $(filter 1,$(words $(value VM_OBJC_CHECK))),$(filter 0 1,$(value VM_OBJC_CHECK))))
$(error VM_OBJC_CHECK must be 0 or 1)
endif
VM_OBJC_CHECK_ENV = $(if $(filter 1,$(VM_OBJC_CHECK)),--env BQUI_OBJC_CHECK_ARGS=1)

vm-smoke-locked:
	$(VM_COPY)
	rm -rf -- '$(VM_SMOKE_OUT)'
	$(SSH) 'rm -rf -- "$(VM_DIR)/smoke" && : > $(VM_DIR)/smoke.log && t0=$$(date "+%Y-%m-%d %H:%M:%S") && \
		$(call VM_OPEN_RUN,$(VM_OPEN_TIMEOUT),open -W -n --stdout $$HOME/$(VM_DIR)/smoke.log --stderr $$HOME/$(VM_DIR)/smoke.log \
			$(VM_OBJC_CHECK_ENV) $(foreach e,$(VM_SMOKE_ENV),--env $(e)) \
			$(VM_DIR)/bqui.app --args --smoke-test=$$HOME/$(VM_DIR)/smoke); rc=$$open_rc; \
		$(call VM_TABLE_LOG,$(VM_DIR)/smoke.log); cat $(VM_DIR)/smoke.log; \
		$(call VM_TABLE_CHECK,$(VM_DIR)/smoke.log); exit $$rc'; rc=$$?; \
	scp -q -P $(VM_PORT) -r $(VM_HOST):$(VM_DIR)/smoke $(VM_SMOKE_OUT) || rc=1; \
	cat $(VM_SMOKE_OUT)/report.json; \
	jq -e '.failed == 0' $(VM_SMOKE_OUT)/report.json > /dev/null || { echo "FAIL: failed smoke checks or no report in $(VM_SMOKE_OUT)/report.json"; rc=1; }; \
	exit $$rc

# Relaunch test: set up a layout and quit (save), relaunch on that state
# and check it came back (check), then relaunch after a simulated crash at
# launch (safe). Each phase is a separate app process.
vm-restore: bundle-$(VM_ARCH)
	$(call VM_SLOT_RUN,vm-restore-locked)

vm-restore-locked:
	$(VM_COPY)
	rm -rf -- '$(VM_RESTORE_OUT)'
	$(SSH) 'rm -rf -- "$(VM_DIR)/restore" && mkdir -p $(VM_DIR)/restore && : > $(VM_DIR)/restore.log; rc=0; \
		t0=$$(date "+%Y-%m-%d %H:%M:%S"); \
		for p in save check safe migrate; do echo "== $$p"; \
			$(call VM_OPEN_RUN,$(VM_OPEN_TIMEOUT),open -W -n --stdout $$HOME/$(VM_DIR)/restore.log --stderr $$HOME/$(VM_DIR)/restore.log \
				$(VM_OBJC_CHECK_ENV) $(VM_DIR)/bqui.app --args --smoke-test=$$HOME/$(VM_DIR)/restore --smoke-restore=$$p); \
			if [ $$open_rc -ne 0 ]; then rc=1; fi; \
			grep -h "\"ok\": false" -B1 $(VM_DIR)/restore/report-restore-$$p.json; \
			test -f $(VM_DIR)/restore/report-restore-$$p.json || rc=1; \
		done; $(call VM_TABLE_LOG,$(VM_DIR)/restore.log); \
		grep -i "error\|panic" $(VM_DIR)/restore.log | tail -20; \
		$(call VM_TABLE_CHECK,$(VM_DIR)/restore.log); exit $$rc'; rc=$$?; \
	scp -q -P $(VM_PORT) -r $(VM_HOST):$(VM_DIR)/restore $(VM_RESTORE_OUT) || rc=1; \
	jq -c '.checks[] | {name, ok, detail}' $(VM_RESTORE_OUT)/report-restore-*.json; \
	for p in save check safe migrate; do f=$(VM_RESTORE_OUT)/report-restore-$$p.json; \
		jq -e '.failed == 0 and all(.checks[]; .ok)' $$f > /dev/null || { echo "FAIL: failed restore checks or no report in $$f"; rc=1; }; \
	done; exit $$rc

# Run the --profile workload (fixture data) in the VM and fetch per-phase
# CPU/heap profiles, profile.json and native sample/vmmap/leaks output into
# dist/profile-vm. PROFILE_ONLY=query,churn limits the phases. Pass
# LDFLAGS='-X main.version=prof' to keep symbols for macOS sample.
# Phases: idle, query, scroll-seq, scroll-random, autofit, copy, json,
# query-storage and the same grid phases with -storage, explorer,
# explorer-filter, job-details, history-sql, history-select, editor,
# editor-typical, lineage, editor-burst, editor-corpus, window-1, window-2,
# window-2-closed, doc-switch, wasm-stress, compose, settings-open,
# settings-closed, churn,
# idle-after. Grid phases read the rows their query phase loads.
# editor-corpus runs only with PROFILE_CORPUS set to bqlang's
# e2e/testdata/bqlint_corpus folder, which is copied to the test Mac.
# VM_PROFILE_ENV sets environment variables for the app, for example
# VM_PROFILE_ENV=BQUI_OBJC_SAFE=1 to profile the objc bridge's safe paths,
# or VM_PROFILE_ENV=BQUI_PROF_JOBS=<folder on the test Mac> to have
# job-details also show the jobs.get JSON files in that folder (a reported
# job, copied there by hand, that must stay out of the repository).
PROFILE_ONLY ?=
PROFILE_CORPUS ?=
VM_PROFILE_ENV ?=
vm-profile: bundle-$(VM_ARCH)
	tools/vmslot.sh --all '$(VM_LOCK)' '$(VM_MINI)' $(VM_SLOTS) -- $(MAKE) --no-print-directory vm-profile-locked

vm-profile-locked:
	$(VM_COPY)
	@# A corpus from the Go module cache arrives read-only.
	$(SSH) 'if [ -d "$(VM_DIR)/corpus" ]; then chmod -R u+w -- "$(VM_DIR)/corpus"; fi; rm -rf -- "$(VM_DIR)/corpus"'
	$(if $(PROFILE_CORPUS),scp -q -P $(VM_PORT) -r '$(PROFILE_CORPUS)' $(VM_HOST):$(VM_DIR)/corpus)
	$(SSH) 'rm -rf -- "$(VM_DIR)/profile" && : > $(VM_DIR)/profile.log && \
		$(call VM_OPEN_RUN,$(VM_PROFILE_TIMEOUT),open -W -n --env BQUI_PROF_ONLY=$(PROFILE_ONLY) \
			--env BQUI_PROF_CORPUS=$(if $(PROFILE_CORPUS),$$HOME/$(VM_DIR)/corpus) \
			$(foreach e,$(VM_PROFILE_ENV),--env $(e)) \
			--stdout $$HOME/$(VM_DIR)/profile.log --stderr $$HOME/$(VM_DIR)/profile.log \
			$(VM_DIR)/bqui.app --args --smoke-test=$$HOME/$(VM_DIR)/profile --profile); rc=$$open_rc; \
		grep -E "^profile " $(VM_DIR)/profile.log; exit $$rc'
	rm -rf -- '$(DIST)/profile-vm' && scp -q -P $(VM_PORT) -r $(VM_HOST):$(VM_DIR)/profile $(DIST)/profile-vm
	cp $(DIST)/darwin-$(VM_ARCH)/bqui $(DIST)/profile-vm/bqui.bin
	test -f $(DIST)/profile-vm/profile.json
	@# open -W does not pass on the app's exit status, so failed phase
	@# assertions show only as main's fatal line in the log. Other
	@# "bqui: " lines are warnings. grep exits 1 when the fatal line is
	@# absent and 2 when the log is missing: only 1 passes.
	$(SSH) 'grep "^bqui: profile: phase assertions failed" $(VM_DIR)/profile.log; test $$? -eq 1'

# Cross-compile darwin-bearing packages' tests for darwin/$(VM_ARCH) and run
# them on the test Mac: the first pass uses the objc bridge's fast paths (the
# default), then the appkit tests run again with its safety valve on
# (BQUI_OBJC_SAFE=1; the objc tests rerun themselves that way). Pure-Go
# packages are covered locally by `make test`; use `make vm-test-all` to run
# every package's tests on the Mac.
# Each binary times out after VMTEST_TIMEOUT (the ui binary after
# VMTEST_UI_TIMEOUT): a hung test panics with
# every goroutine's stack instead of running on and skewing the Mac's
# timings for every other run. Each binary is its own queued job and
# holds one slot only.
# VMTEST_RUN, when set, is a test name regex passed as -test.run to every
# binary (vm-test, vm-test-one and vm-test-all alike), for gates that
# need only some tests: make vm-test-one VMTEST_RUN='^TestA$|Listing'.
# The value is taken as written, on the command line or from the
# environment: a $ needs no doubling ($$ still works, as two end anchors).
# Empty runs every test. A binary with no matching test passes, but the
# run lists such binaries at the end so a mistyped pattern shows. A
# value with a single quote is refused: it could not be quoted for the
# remote shell. VMTEST_COUNT (default 1) is passed as -test.count, to
# repeat the selected tests when checking a flaky one:
# make vm-test-one VMTEST_RUN='^(TestA)$' VMTEST_COUNT=20. Anything but a
# positive integer is refused.
VMTEST := $(DIST)/vmtest
$(call check_rel,$(VMTEST),VMTEST)
$(call check_under,$(VMTEST),VMTEST)
VMTEST_TIMEOUT ?= 10m
# The internal/ui binary gets longer: its suite alone took 569 s of the
# 600 at v1.6.0 on a guest, so a loaded test Mac pushed it over.
VMTEST_UI_TIMEOUT ?= 15m
VMTEST_RUN ?=
# The raw text: a command-line value is a recursive variable, so a $ in
# the regex would otherwise be read as a make reference ($| is empty).
VMTEST_RUN_RE := $(value VMTEST_RUN)
ifneq (,$(findstring ',$(VMTEST_RUN_RE)))
$(error VMTEST_RUN must not contain a single quote)
endif
VMTEST_COUNT ?= 1
VMTEST_COUNT_REST := $(subst 0,,$(subst 1,,$(subst 2,,$(subst 3,,$(subst 4,,$(subst 5,,$(subst 6,,$(subst 7,,$(subst 8,,$(subst 9,,$(value VMTEST_COUNT)))))))))))
ifneq (1-,$(words $(value VMTEST_COUNT))-$(VMTEST_COUNT_REST)$(filter 0%,$(value VMTEST_COUNT)))
$(error VMTEST_COUNT must be a positive integer)
endif
# -test.run in remote single quotes, inside the local single-quoted
# command (hence '\'').
VMTEST_RUN_FLAG = $(if $(VMTEST_RUN_RE),-test.run '\''$(VMTEST_RUN_RE)'\'')
# VMTEST_BUILD builds the test binaries of the packages that $(1) lists
# and VMTEST_RUN selects (tools/vmtestpkgs.sh reads the test names from
# the sources), so a filtered run neither builds nor copies nor starts a
# binary without a matching test; it lists those packages instead. A
# package's testdata and fixtures folders go next to its binary, in
# <binary>.d, where vm-test-bin runs it, as go test runs in the package.
VMTEST_BUILD = rm -rf -- '$(VMTEST)' && mkdir -p '$(VMTEST)' && \
	all=$$($(1)) && pkgs=$$(printf '%s\n' "$$all" | tools/vmtestpkgs.sh '$(VMTEST_RUN_RE)') && \
	skipped=$$(printf '%s\n' "$$all" | grep -vxF -e "$$pkgs" || true) && \
	if [ -n "$$skipped" ]; then echo "vm-test: no test matches VMTEST_RUN in (not built or run):" $$skipped; fi && \
	for p in $$pkgs; do \
		b=$$(echo $$p | tr / _).test; \
		GOOS=darwin GOARCH=$(VM_ARCH) go test -c $(PUREGO) -o '$(VMTEST)'/$$b $$p || exit 1; \
		d=$$(GOOS=darwin go list -f '{{.Dir}}' $$p) || exit 1; \
		for x in testdata fixtures; do \
			if [ -d "$$d/$$x" ]; then mkdir -p '$(VMTEST)'/$$b.d && cp -R -- "$$d/$$x" '$(VMTEST)'/$$b.d/ || exit 1; fi; \
		done; \
	done
# VMTEST_NONE succeeds, saying so, when no binary was built: the run then
# takes no test Mac.
VMTEST_NONE = { [ -z "$$(find '$(VMTEST)' -name '*.test' -print -quit)" ] && echo "vm-test: no test to run"; }

# vm-test queues one job per test binary (tools/vmtests.sh), so the ui
# binary runs on one slot while the others run elsewhere, then prints each
# binary's output and passes only if every one passed. Each job removes
# its binary from the slot when it ends.
vm-test: puregomod
	$(call VMTEST_BUILD,$(DARWIN_TEST_PKGS))
	$(VMTEST_NONE) || tools/vmtests.sh '$(VMTEST)' -- tools/vmslot.sh $(VM_QUEUE_FLAGS) '$(VM_LOCK)' '$(VM_MINI)' $(VM_SLOTS)

# vm-test-one is vm-test, kept for scripts that call it.
vm-test-one: vm-test

# vm-test-all is vm-test for every package with darwin tests: each binary
# runs once, on the first free slot, so over many runs every slot (and
# macOS version) sees every package.
vm-test-all: puregomod
	$(call VMTEST_BUILD,$(ALL_TEST_PKGS))
	$(VMTEST_NONE) || tools/vmtests.sh '$(VMTEST)' -- tools/vmslot.sh $(VM_QUEUE_FLAGS) '$(VM_LOCK)' '$(VM_MINI)' $(VM_SLOTS)

# vm-test-bin runs test binary VMTEST_BIN on VM_HOST (a queued job of
# vm-test): the appkit binary also with the objc bridge's safety valve
# (BQUI_OBJC_SAFE=1). It removes the binary from the slot afterwards. A
# binary with a <binary>.d folder (VMTEST_BUILD) runs inside it; that
# folder stays on the slot, kept equal to the local one by rsync --delete,
# until make vm-clean or the queue's clean-up removes the worktree's folder.
VMTEST_BIN ?=
vm-test-bin:
	$(if $(filter-out 1,$(words $(VMTEST_BIN)))$(findstring /,$(VMTEST_BIN))$(findstring ',$(VMTEST_BIN)),$(error VMTEST_BIN must be one file name))
	rsync -a -e 'ssh -p $(VM_PORT) -o BatchMode=yes' --rsync-path='mkdir -p $(VM_DIR)/vmtest && rsync' \
		'$(VMTEST)/$(VMTEST_BIN)' $(VM_HOST):$(VM_DIR)/vmtest/
	$(if $(wildcard $(VMTEST)/$(VMTEST_BIN).d),rsync -a --delete -e 'ssh -p $(VM_PORT) -o BatchMode=yes' \
		'$(VMTEST)/$(VMTEST_BIN).d/' $(VM_HOST):$(VM_DIR)/vmtest/$(VMTEST_BIN).d/)
	$(SSH) 'cd $(VM_DIR)/vmtest && rc=0; zero=""; b=$(VMTEST_BIN); wd=.; if [ -d "$$b.d" ]; then wd=$$b.d; fi; \
		to=$(VMTEST_TIMEOUT); case $$b in *_internal_ui.test) to=$(VMTEST_UI_TIMEOUT);; esac; \
		run() { { (cd "$$wd" && "$$OLDPWD/$$b" -test.count=$(VMTEST_COUNT) -test.timeout $$to $(VMTEST_RUN_FLAG)); echo $$? > .status.$$b; } 2>&1 | tee .out.$$b; \
			[ "$$(cat .status.$$b)" = 0 ] || rc=1; if grep -q "no tests to run" .out.$$b; then zero="$$zero $$1"; fi; }; \
		echo "== $$b"; run "$$b"; \
		case $$b in *_internal_appkit.test) echo "== $$b (BQUI_OBJC_SAFE=1)"; BQUI_OBJC_SAFE=1 run "$$b (BQUI_OBJC_SAFE=1)";; esac; \
		if [ -n "$$zero" ]; then echo "vm-test: no test matched VMTEST_RUN in:$$zero"; fi; \
		rm -f -- ".out.$$b" ".status.$$b" "$$b"; exit $$rc'

# vm-clean removes this worktree's folder (VM_DIR) from every test Mac in
# VM_SLOTS, holding every slot's lock so it never pulls the bundle from
# under a run of this worktree. Run it when a worktree is done with. (The
# queue also removes guests' copies untouched for 12 hours when a guest
# runs low on disk.) It refuses the main checkout's VM_DIR (bqui-dev):
# on the Mini that folder holds the user's own builds. The comparison
# ignores case, as the Mini's file system does (BQUI-DEV is the same
# folder).
lowercase = $(subst A,a,$(subst B,b,$(subst C,c,$(subst D,d,$(subst E,e,$(subst F,f,$(subst G,g,$(subst H,h,$(subst I,i,$(subst J,j,$(subst K,k,$(subst L,l,$(subst M,m,$(subst N,n,$(subst O,o,$(subst P,p,$(subst Q,q,$(subst R,r,$(subst S,s,$(subst T,t,$(subst U,u,$(subst V,v,$(subst W,w,$(subst X,x,$(subst Y,y,$(subst Z,z,$(1)))))))))))))))))))))))))))
VM_CLEAN_GUARD = $(if $(filter bqui-dev,$(call lowercase,$(VM_DIR))),$(error vm-clean refuses VM_DIR=$(VM_DIR): on the Mini that folder is bqui-dev, which holds the user's own builds))
vm-clean:
	$(VM_CLEAN_GUARD)tools/vmslot.sh --all '$(VM_LOCK)' '$(VM_MINI)' $(VM_SLOTS) -- $(MAKE) --no-print-directory vm-clean-locked

vm-clean-locked:
	$(VM_CLEAN_GUARD)for h in $(VM_SLOTS); do \
		ssh -p $(VM_PORT) -o BatchMode=yes $$h 'if [ -d "$(VM_DIR)/corpus" ]; then chmod -R u+w -- "$(VM_DIR)/corpus"; fi; rm -rf -- "$(VM_DIR)"' || exit 1; \
		echo "removed $(VM_DIR) on $$h"; \
	done

# Real on-screen capture (Liquid Glass included). Needs Screen Recording
# permission for /usr/libexec/sshd-session on the test Mac (one-time, GUI).
# Runs the smoke flow (fixture data) and captures the state it leaves behind.
vm-screen: bundle-$(VM_ARCH)
	tools/vmslot.sh --all '$(VM_LOCK)' '$(VM_MINI)' $(VM_SLOTS) -- $(MAKE) --no-print-directory vm-screen-locked

vm-screen-locked:
	$(VM_COPY)
	$(SSH) 'pkill -x bqui; rm -f -- "$(VM_DIR)/shot/report.json"; \
		: > $(VM_DIR)/shot.log; \
		open -n --stdout $$HOME/$(VM_DIR)/shot.log --stderr $$HOME/$(VM_DIR)/shot.log \
			$(VM_DIR)/bqui.app --args --smoke-test=$$HOME/$(VM_DIR)/shot --smoke-hold=20s; \
		for i in $$(seq 360); do test -f $(VM_DIR)/shot/report.json && break; sleep 0.5; done; \
		sleep 1; screencapture -x $(VM_DIR)/screen.png; rc=$$?; pkill -x bqui; tail -3 $(VM_DIR)/shot.log; exit $$rc'
	scp -q -P $(VM_PORT) $(VM_HOST):$(VM_DIR)/screen.png $(DIST)/screen-vm.png
	@echo "wrote $(DIST)/screen-vm.png"

clean:
	rm -rf -- '$(DIST)'

# Writes the modfile and the module copy under $(PUREGO_DIR): about 110 MB
# of rewritten files plus hard links, reused while the module version stays.
# The project's go.mod is never modified.
puregomod:
	go run ./tools/puregomod -o '$(PUREGO_DIR)' \
		-mod "$$(go list -m -f '{{.Dir}}' github.com/goccy/googlesqlwasm2go)"

FORCE:
