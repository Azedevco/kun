#!/bin/sh
# Builds kun from this source tree and installs it into a prefix. No root needed.
set -eu

usage() {
	cat <<'END'
usage: ./install.sh [--prefix DIR] [--uninstall] [--no-completions]

Builds kun with Go and installs DIR/bin/kun and the shell completions under DIR/share.
DIR is ~/.local unless --prefix or the PREFIX variable says otherwise.
VERSION sets the version the binary reports.
END
}

prefix=${PREFIX:-}
uninstall=
completions=1
while [ $# -gt 0 ]; do
	case $1 in
	--prefix)
		[ $# -ge 2 ] && [ -n "$2" ] || { echo "install.sh: --prefix needs a folder" >&2; exit 2; }
		prefix=$2
		shift
		;;
	--prefix=?*) prefix=${1#--prefix=} ;;
	--uninstall) uninstall=1 ;;
	--no-completions) completions= ;;
	-h | --help) usage; exit 0 ;;
	*) echo "install.sh: unknown argument $1" >&2; usage >&2; exit 2 ;;
	esac
	shift
done
if [ -z "$prefix" ]; then
	[ -n "${HOME:-}" ] || { echo "install.sh: HOME is not set, give --prefix" >&2; exit 2; }
	prefix=$HOME/.local
fi
case $prefix in
/*) ;;
*) prefix=$PWD/$prefix ;;
esac

bin=$prefix/bin/kun
bash_completion=$prefix/share/bash-completion/completions/kun
zsh_completion=$prefix/share/zsh/site-functions/_kun
fish_completion=$prefix/share/fish/vendor_completions.d/kun.fish

if [ -n "$uninstall" ]; then
	for f in "$bin" "$bash_completion" "$zsh_completion" "$fish_completion"; do
		if [ -f "$f" ]; then
			rm -f -- "$f"
			echo "removed $f"
		fi
	done
	echo "kun is not installed in $prefix. Its cache (on Linux ~/.cache/kun) is kept."
	exit 0
fi

src=$(cd "$(dirname "$0")" && pwd)
command -v go >/dev/null 2>&1 || {
	echo "install.sh: Go 1.24 or newer is needed to build kun: https://go.dev/dl/" >&2
	exit 1
}
[ -f "$src/../KotlineLSP/go.mod" ] || {
	echo "install.sh: the language server has to lie next to this folder:" >&2
	echo "  git clone https://github.com/Azedevco/KotlineLSP \"$src/../KotlineLSP\"" >&2
	exit 1
}

tmp=$(mktemp -d)
trap 'rm -rf -- "${tmp:?}"' EXIT
trap 'exit 130' INT TERM

echo "building kun..."
(
	cd "$src"
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w${VERSION:+ -X main.Version=$VERSION}" -o "$tmp/kun" ./cmd/kun
)

# Written beside the target and renamed over it: a running kun keeps its old file.
put() { # source target mode
	mkdir -p "$(dirname "$2")"
	cp "$1" "$2.new"
	chmod "$3" "$2.new"
	mv -f "$2.new" "$2"
	echo "installed $2"
}

put "$tmp/kun" "$bin" 755
if [ -n "$completions" ]; then
	"$tmp/kun" completion bash >"$tmp/bash"
	"$tmp/kun" completion zsh >"$tmp/zsh"
	"$tmp/kun" completion fish >"$tmp/fish"
	put "$tmp/bash" "$bash_completion" 644
	put "$tmp/zsh" "$zsh_completion" 644
	put "$tmp/fish" "$fish_completion" 644
fi

case :${PATH:-}: in
*":$prefix/bin:"*) ;;
*) echo "note: $prefix/bin is not in PATH" ;;
esac
echo "done: run \`kun doctor\` to check what kun needs"
