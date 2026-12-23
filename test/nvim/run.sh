#!/bin/sh
# Headless tests of the Neovim plugin against a fake kun. NVIM chooses the Neovim.
set -eu
repo=$(cd "$(dirname "$0")/../.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
tmp=$(cd "$tmp" && pwd -P)

mkdir -p "$tmp/project/app/src"
touch "$tmp/project/settings.gradle.kts"
printf 'package a\nval \303\251 = 1; val y = x\n' >"$tmp/project/app/src/Main.kt"
printf 'package a\n' >"$tmp/project/app/src/Other.kt"

cd "$tmp/project"
export XDG_CONFIG_HOME="$tmp/config" XDG_DATA_HOME="$tmp/data" XDG_STATE_HOME="$tmp/state" \
	XDG_CACHE_HOME="$tmp/cache" KUN_SPEC_REPO="$repo" KUN_SPEC_PROJECT="$tmp/project"

for case in default off other; do
	KUN_SPEC_CASE=$case timeout 60 "${NVIM:-nvim}" --headless --clean -i NONE -n \
		--cmd "set rtp^=$repo" --cmd "luafile $repo/test/nvim/startup.lua" app/src/Main.kt </dev/null
done

KUN_FAKE_RECORD="$tmp/record" timeout 120 "${NVIM:-nvim}" --headless --clean -i NONE -n \
	--cmd "set rtp^=$repo columns=200" -c "luafile $repo/test/nvim/start.lua" app/src/Main.kt </dev/null

# the session that was running at exit got `quit` and ended by itself
if ! tail -n 2 "$tmp/record" | tr '\n' ' ' | grep -q '^command quit end $'; then
	echo "FAIL: leaving Neovim did not end the session:"
	tail -n 5 "$tmp/record"
	exit 1
fi

# the help file is well formed
cp -r "$repo/doc" "$tmp/doc"
"${NVIM:-nvim}" --headless --clean -i NONE -c "helptags $tmp/doc" -c 'qall!' 2>"$tmp/helptags"
if [ -s "$tmp/helptags" ]; then
	cat "$tmp/helptags"
	exit 1
fi
echo ok
