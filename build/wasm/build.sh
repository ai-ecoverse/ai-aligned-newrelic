#!/usr/bin/env bash
# Adapted from ai-ecoverse/homescoop packages/wasi-newrelic (Apache-2.0).
# Build the local fork, not HomeScoop's older upstream source archive.
set -euo pipefail
cd "$(dirname "$0")/../.."
root=$PWD
recipe=e2e38acf9809856a976b32c9e59014a2aeaec92b
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
src="$work/src"
out="$work/wasi-newrelic"
mkdir -p "$src" "$out/host" "$out/bin"
export GOTOOLCHAIN=go1.27.4 GOWORK=off GOFLAGS= CGO_ENABLED=0
[[ $(go env GOVERSION) == "$GOTOOLCHAIN" ]]

# Fetch only the pinned build inputs. Never patch the checkout or module cache.
fetch() {
  curl --retry 3 --max-time 90 -fsSL "https://raw.githubusercontent.com/ai-ecoverse/homescoop/$recipe/packages/wasi-newrelic/$1" -o "$2"
  printf '%s  %s\n' "$3" "$2" | shasum -a 256 -c -
}
fetch patches/0001-wasip1-build.patch "$work/1.patch" dd32dbd77333cb6d63216932f413e689b89bf5af7b808c9ffa339648d6ce64f0
fetch patches/0002-wasip1-slicc-host.patch "$work/2.patch" aa434b90a62af64d706944e457ee52f347c8b220b73d53502553d033e84df43c
fetch patches/0003-wasip1-unavailable-commands.patch "$work/3.patch" e459358e2a7720e09c63dacfa18d903b4dd39eae77d202aaa8d142618da1f7f8
fetch package/host/newrelic-host.mjs "$out/host/newrelic-host.mjs" 8471da0a358d1a2573d965641deef86c4ddb9a80fe25bb80d066a0c4243652f6
cp LICENSE README.md build/wasm/package.json "$out/"
cp -R go.mod go.sum cmd internal pkg "$src/"
cd "$src"
go mod vendor
for patchfile in "$work"/*.patch; do
  patch -p1 -F 0 < "$patchfile"
done
version=$(node -p 'require(process.argv[1]).version' "$out/package.json")
for name in newrelic newrelic-ro; do
  tags=''
  if [[ $name == newrelic-ro ]]; then tags=readonly; fi
  target="$out/bin/$name.wasm"
  GOOS=wasip1 GOARCH=wasm go build -mod=vendor -trimpath -buildvcs=false -tags="$tags" \
    -ldflags="-s -w -buildid= -X main.appName=$name -X github.com/newrelic/newrelic-cli/internal/cli.version=$version" \
    -o "$target" ./cmd/newrelic
  # Leave space for the host in a 64 MiB Cloudflare Dynamic Worker.
  if (( $(wc -c <"$target") > 62 * 1024 * 1024 )); then echo "$name exceeds 62 MiB" >&2; exit 1; fi
  chmod 755 "$target"
  shasum -a 256 "$target"
done
node "$root/build/wasm/notices.mjs" "$(go env GOROOT)" "$out"
node "$root/build/wasm/smoke.mjs" "$out"
cd "$root"
mkdir -p dist
rm -rf dist/wasi-newrelic
mv "$out" dist/wasi-newrelic
