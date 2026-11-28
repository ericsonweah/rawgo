#!/usr/bin/env bash
set -euo pipefail

# RawGo 3-Engine Multi-Browser Conformance Runner (Blink/Chromium + Gecko/Firefox + WebKit/Safari Engine)
# Uses 100% standard W3C WebDriver HTTP JSON from Go's standard library (zero npm / Playwright / Selenium deps).

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"

if [ "$(uname -s)" = "Linux" ] && command -v chromedriver >/dev/null 2>&1 && command -v geckodriver >/dev/null 2>&1 && command -v WebKitWebDriver >/dev/null 2>&1; then
  echo "=== Running Native Linux 3-Engine Browser Matrix (Chromium + Firefox + WebKitGTK) ==="
  if ! command -v MiniBrowser >/dev/null 2>&1; then
    MB_PATH="$(find /usr/lib /usr/libexec -name MiniBrowser -type f 2>/dev/null | head -n 1 || true)"
    if [ -n "$MB_PATH" ] && [ -w /usr/local/bin ]; then
      ln -sf "$MB_PATH" /usr/local/bin/MiniBrowser
    elif [ -n "$MB_PATH" ] && command -v sudo >/dev/null 2>&1; then
      sudo ln -sf "$MB_PATH" /usr/local/bin/MiniBrowser || true
    fi
  fi
  xvfb-run -a bash -c '
    set -euo pipefail
    chromedriver --port=4444 --allowed-ips="" >/tmp/chromedriver.log 2>&1 &
    CPID=$!
    geckodriver --host 127.0.0.1 --port 4445 >/tmp/geckodriver.log 2>&1 &
    GPID=$!
    WebKitWebDriver --host=127.0.0.1 --port=4446 >/tmp/webkitdriver.log 2>&1 &
    WPID=$!
    trap "kill $CPID $GPID $WPID 2>/dev/null || true" EXIT
    sleep 2
    cd "'"$REPO_ROOT"'/mvc"
    RAWGO_CHROME_WEBDRIVER_URL="http://127.0.0.1:4444" \
    RAWGO_FIREFOX_WEBDRIVER_URL="http://127.0.0.1:4445" \
    RAWGO_WEBKIT_WEBDRIVER_URL="http://127.0.0.1:4446" \
    RAWGO_WEBKIT_BROWSER_NAME="MiniBrowser" \
    RAWGO_REQUIRE_ALL_3_BROWSERS="1" \
    CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local \
    go test -v -count=1 -run "^TestMultiBrowserEngineMatrix_SSR_CSRF_LiveWS_SDSPA_And_EventFabric$" .
  '
  exit 0
fi

if command -v docker >/dev/null 2>&1; then
  echo "=== Running Containerized 3-Engine W3C WebDriver Matrix (Chromium/Blink + Firefox/Gecko + WebKitGTK/Safari Engine) ==="
  LINUX_ARCH="amd64"
  if [ "$(uname -m)" = "arm64" ] || [ "$(uname -m)" = "aarch64" ]; then
    LINUX_ARCH="arm64"
  fi
  MB_BIN="$(mktemp /tmp/rawgo-mb-linux.XXXXXX)"
  trap 'rm -f "$MB_BIN"' EXIT
  (cd "$REPO_ROOT/mvc" && GOOS=linux GOARCH="$LINUX_ARCH" CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local \
    go test -c -o "$MB_BIN" .)
  chmod +x "$MB_BIN"

  docker run --rm --shm-size=2g -v "$REPO_ROOT:/src:ro" -v "$MB_BIN:/usr/local/bin/rawgo-mb-test:ro" debian:bookworm-slim bash -c '
    set -euo pipefail
    export DEBIAN_FRONTEND=noninteractive
    apt-get update -qq
    apt-get install -y -qq --no-install-recommends \
      ca-certificates curl xz-utils xvfb xauth dbus-x11 \
      chromium chromium-driver \
      firefox-esr \
      webkit2gtk-driver libwebkit2gtk-4.1-0 >/dev/null

    ARCH="$(uname -m)"
    if [ "$ARCH" = "x86_64" ]; then GECKO_ARCH="linux64"; else GECKO_ARCH="linux-aarch64"; fi
    if ! command -v geckodriver >/dev/null 2>&1; then
      curl -fsSL "https://github.com/mozilla/geckodriver/releases/download/v0.35.0/geckodriver-v0.35.0-${GECKO_ARCH}.tar.gz" | tar -xz -C /usr/local/bin
      chmod +x /usr/local/bin/geckodriver
    fi

    if ! command -v MiniBrowser >/dev/null 2>&1; then
      MB_PATH="$(find /usr/lib /usr/libexec -name MiniBrowser -type f 2>/dev/null | head -n 1 || true)"
      if [ -n "$MB_PATH" ]; then
        ln -sf "$MB_PATH" /usr/local/bin/MiniBrowser
      fi
    fi

    xvfb-run -a bash -c "
      set -euo pipefail
      chromedriver --port=4444 --allowed-ips=\"\" >/tmp/chromedriver.log 2>&1 &
      CPID=\$!
      geckodriver --host 127.0.0.1 --port 4445 >/tmp/geckodriver.log 2>&1 &
      GPID=\$!
      WebKitWebDriver --host=127.0.0.1 --port=4446 >/tmp/webkitdriver.log 2>&1 &
      WPID=\$!
      trap \"kill \$CPID \$GPID \$WPID 2>/dev/null || true\" EXIT
      sleep 2
      cd /src/mvc
      RAWGO_CHROME_WEBDRIVER_URL=\"http://127.0.0.1:4444\" \
      RAWGO_FIREFOX_WEBDRIVER_URL=\"http://127.0.0.1:4445\" \
      RAWGO_WEBKIT_WEBDRIVER_URL=\"http://127.0.0.1:4446\" \
      RAWGO_WEBKIT_BROWSER_NAME=\"MiniBrowser\" \
      RAWGO_REQUIRE_ALL_3_BROWSERS=\"1\" \
      /usr/local/bin/rawgo-mb-test -test.v -test.count=1 -test.run \"^TestMultiBrowserEngineMatrix_SSR_CSRF_LiveWS_SDSPA_And_EventFabric\$\"
    "
  '
  exit 0
fi

echo "ERROR: Neither native Linux WebDrivers nor Docker is available." >&2
exit 1
