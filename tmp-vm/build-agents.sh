#!/bin/bash
# Makes the Windows agents folder on any computer: build-agents.sh OUTPUT_FOLDER
set -euo pipefail
out=$1; work=$(mktemp -d); mkdir -p "$out"
npm install --prefix "$out" --os=win32 --cpu=x64 --ignore-scripts --no-package-lock --no-save --no-fund --no-audit @opencode/cli@2.7.0 @qwen-code/qwen-code@0.35.1
cp "$out/node_modules/@opencode/cli-windows-x64-baseline/bin/opencode.exe" "$out/node_modules/@opencode/cli/bin/opencode.exe"
rm -rf "$out/node_modules/.bin" "$out/node_modules/.package-lock.json" "$out/node_modules/@opencode/"cli-windows-*
npm install --prefix "$work" --no-fund --no-audit cmd-shim@7.0.0 >/dev/null
cat > "$work/shims.cjs" <<'J'
const shim=require("cmd-shim"),fs=require("fs"),path=require("path");const out=path.resolve(process.argv[2]);
(async()=>{for(const p of ["@opencode/cli","@qwen-code/qwen-code"]){const d=path.join(out,"node_modules",p);for(const [n,f] of Object.entries(JSON.parse(fs.readFileSync(d+"/package.json")).bin))await shim(path.join(d,f),path.join(out,n))}})();
J
node "$work/shims.cjs" "$out"
for d in "$out" "$out"/node_modules/* "$out"/node_modules/@*/*; do [ -d "$d" ] && (cd "$d" && echo "$(find . -type f | LC_ALL=C sort | xargs -d "\n" sha256sum | sha256sum | cut -c1-16) ${d#"$out"} $(sed -n "s/^  *\"version\": //p" package.json 2>/dev/null | head -1)"); done; sha256sum "$out"/*.cmd
