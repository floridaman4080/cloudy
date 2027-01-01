#!/usr/bin/env bash
# Stage the Windows x64 controller where MyGo collects platform resources.
set -euo pipefail

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
sidecar="$root/internal/connect/sidecar"
resources="$root/resources/windows-amd64"
mkdir -p "$resources"
work=$(mktemp -d "$resources/.connect-runtime.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
runtime="$work/connect-runtime"
mkdir "$runtime"
cp "$sidecar/controller.mjs" "$sidecar/package.json" "$sidecar/package-lock.json" "$runtime/"
cp "$root/internal/plugin/netease_native_fm.js" "$runtime/"
cp -R "$sidecar/nim-runtime" "$runtime/"
unzip -p "$root/internal/app/bundled/netease.zip" index.js > "$runtime/index.js"
unzip -p "$root/internal/app/bundled/netease.zip" LICENSE > "$runtime/LICENSE-netease.txt"

node_archive=node-v24.12.0-win-x64
node_sha=9c125f61ae947b52e779095830f9cac267846a043ef7192183c84016aaad2812
curl -fsSL --retry 2 -o "$work/node.zip" "https://nodejs.org/dist/v24.12.0/$node_archive.zip"
node -e '
  const fs = require("node:fs"), crypto = require("node:crypto");
  const actual = crypto.createHash("sha256").update(fs.readFileSync(process.argv[1])).digest("hex");
  if (actual !== process.argv[2]) throw Error("Windows Node archive checksum mismatch");
' "$work/node.zip" "$node_sha"
unzip -p "$work/node.zip" "$node_archive/node.exe" > "$runtime/node.exe"
unzip -p "$work/node.zip" "$node_archive/LICENSE" > "$runtime/LICENSE-node.txt"

# node-nim's postinstall uses these targets even on a Linux build host.
npm_config_platform=win32 npm_config_arch=x64 npm ci --omit=dev --no-audit --no-fund --prefix "$runtime"
node - "$runtime/node_modules/node-nim/build/Release/node-nim.node" <<'JS'
const fs = require("node:fs");
const bytes = fs.readFileSync(process.argv[2]);
const header = bytes.readUInt32LE(0x3c);
if (bytes.toString("ascii", 0, 2) !== "MZ" ||
    bytes.readUInt32LE(header) !== 0x4550 ||
    bytes.readUInt16LE(header + 4) !== 0x8664) {
  throw Error("node-nim did not install a Windows x64 binary");
}
JS
rm -- "$runtime/package-lock.json"
rm -rf -- "$runtime/node_modules/.bin" "$resources/connect-runtime"
mv -- "$runtime" "$resources/connect-runtime"
