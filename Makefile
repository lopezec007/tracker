.PHONY: build test e2e run demo clean dist install rehearse android android-test android-release android-install

# Git description baked into the binary as the build id (see `tracker -version`);
# the semantic version itself lives in main.go.
VERSION ?= $(shell git describe --tags --match 'v*' --always --dirty 2>/dev/null || echo dev)
LDFLAGS  = -X main.build=$(VERSION)

# A scratch database for `make run` / `make demo` (its name must end in _dev).
DEV_DB ?= postgres:///tracker_dev?host=/var/run/postgresql

build:
	go build -ldflags "$(LDFLAGS)" -o tracker .

# Database tests need TRACKER_TEST_DATABASE_URL (see internal/testdb); they skip without it.
test:
	go vet ./... && go test ./...

# The end-to-end tests: the web UI in Chromium and Firefox against a scratch
# database of demo data. Needs TRACKER_E2E_DATABASE_URL (see
# e2e/playwright.config.js) and Node; the browsers are installed once with
# `cd e2e && npx playwright install chromium firefox`.
e2e:
	cd e2e && (test -d node_modules || npm install) && npx playwright test

# A development server on the dev database: the phones' API on 127.0.0.1:8081
# and the web UI on http://127.0.0.1:8082/, served from static/ as it is on
# disk (edit and reload), with no portal in front: every request is taken to
# be from DEV_USER, one of the demo data's users (make demo first).
DEV_USER ?= Alex
run: build
	./tracker -addr 127.0.0.1:8081 -web-addr 127.0.0.1:8082 -db "$(DEV_DB)" -static static -dev-user "$(DEV_USER)"

# Wipe the dev database's tracker schema and fill it with demo data: a few
# entities with a month of made-up history around Montreal, and the users
# Alex and Jordan (schemas core and tracker, as the installed service has
# them; cmd/devtool). Stop `make run` first.
demo:
	go run ./cmd/devtool demo "$(DEV_DB)"

# Static linux/amd64 binary for deployment (pure Go, no cgo, also the SQLite
# driver that `tracker import-sqlite` reads a 0.1.x file with: runs on any
# x86-64 Linux, including Debian 13).
dist:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w $(LDFLAGS)" -o dist/tracker .
	@echo "built dist/tracker ($(VERSION))"

# Install behind the Burrow portal on this machine (needs root, and Burrow
# installed). Builds the binary if Go is available; otherwise pass a prebuilt
# one: make install BIN=dist/tracker
install:
	./deploy/install.sh $(BIN)

# Rehearse everything deploy/ does, as root in a throwaway namespace (burrow's
# deploy/rehearse): tracker 0.1.0 installed and filled, moved into Burrow's
# database, every answer compared, the purge. Needs the burrow checkout beside
# this one and no sudo: see deploy/rehearse.sh.
rehearse:
	deploy/rehearse.sh

# Android app (android/): needs a JDK and the Android SDK, see android/SETUP.md.
# Non-login shells may not have sourced /etc/profile.d/android.sh, so fall
# back to the standard location.
export ANDROID_HOME ?= /opt/android-sdk

android:
	cd android && ./gradlew assembleDebug
	@echo "built android/app/build/outputs/apk/debug/app-debug.apk"

android-test:
	cd android && ./gradlew test

# Signed release APK (android/keystore.properties must exist) copied to dist/.
android-release:
	cd android && ./gradlew assembleRelease
	mkdir -p dist
	cp android/app/build/outputs/apk/release/app-release.apk dist/tracker-$(VERSION).apk
	@echo "built dist/tracker-$(VERSION).apk"

# Install the debug build on the phone on adb.
android-install:
	cd android && ./gradlew installDebug

clean:
	rm -f tracker
	rm -rf dist e2e/test-results e2e/playwright-report
