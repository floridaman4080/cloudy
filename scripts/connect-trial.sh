#!/usr/bin/env bash
# Build the portable Windows x64 Connect trial in the requested output directory.
set -euo pipefail

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
if [[ $# != 1 ]]; then
  echo "Usage: $0 OUTPUT_DIR" >&2
  exit 2
fi
mkdir -p -- "$1"
out=$(cd -- "$1" && pwd)
version=1.5.6-test.5
name="Cloudy-$version-windows-x64"
work=$(mktemp -d "$out/.$name.XXXXXX")
trap 'rm -rf -- "$work"' EXIT

cd -- "$root"
bash scripts/connect-runtime.sh
CGO_ENABLED=0 go tool mygo build -platform windows/amd64 -skip-installer -version "$version" -o "$work/build"
stage="$work/$name"
mv -- "$work/build/windows-amd64" "$stage"
test -s "$stage/Cloudy.exe"
test -s "$stage/connect-runtime/node_modules/node-nim/build/Release/node-nim.node"
cmp <(unzip -p internal/app/bundled/netease.zip index.js) "$stage/connect-runtime/index.js"
grep -Fxq 'connect-runtime' "$stage/.mygo-files"
cp LICENSE scripts/connect-trial/试用说明.txt "$stage/"
{
  git log -1 --format='源码提交：%H'
  echo '构建验证：MyGo Windows x64 构建、运行时架构、内置插件内容和打包文件清单。'
  echo 'Windows 启动和手机实际播放效果待实机验证。'
  go version -m "$stage/Cloudy.exe"
} > "$stage/构建信息.txt"
(cd -- "$work" && zip -qr "$name.zip" "$name")
unzip -tq "$work/$name.zip"
mv -f -- "$work/$name.zip" "$out/$name.zip"
echo "$out/$name.zip"
