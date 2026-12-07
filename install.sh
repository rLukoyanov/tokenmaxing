#!/usr/bin/env sh
# Build and install tokenmaxing, then add the install directory to PATH.
set -eu

PROG=tokenmaxing
PREFIX=${PREFIX:-"$HOME/.local/bin"}
ADD_TO_PATH=1

usage() {
	cat <<EOF
Usage: ./install.sh [options]

Build $PROG and install it to PREFIX (default: \$HOME/.local/bin).
The install directory is added to your shell profile unless it is already on
PATH.

Options:
  --prefix DIR   Install into DIR (default: \$HOME/.local/bin).
  --no-path      Do not modify any shell profile.
  -h, --help     Show this help.

Environment:
  PREFIX         Same as --prefix.
  GO             Go executable to use (default: go).
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--prefix)
		[ $# -ge 2 ] || {
			echo "install: --prefix needs a value" >&2
			exit 2
		}
		PREFIX=$2
		shift 2
		;;
	--prefix=*)
		PREFIX=${1#--prefix=}
		shift
		;;
	--no-path)
		ADD_TO_PATH=0
		shift
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		echo "install: unknown option: $1" >&2
		usage >&2
		exit 2
		;;
	esac
done

# Expand a leading ~ that the shell did not expand, e.g. --prefix=~/bin.
case "$PREFIX" in
"~") PREFIX=$HOME ;;
"~/"*) PREFIX=$HOME/${PREFIX#\~/} ;;
esac

if [ -z "$PREFIX" ]; then
	echo "install: --prefix must not be empty" >&2
	exit 2
fi

# A relative prefix would produce a relative PATH entry. Resolve it against
# the directory the installer was invoked from.
case "$PREFIX" in
/*) ;;
*) PREFIX="$(pwd)/$PREFIX" ;;
esac
while [ "$PREFIX" != "/" ] && [ "${PREFIX%/}" != "$PREFIX" ]; do
	PREFIX=${PREFIX%/}
done

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
cd "$SCRIPT_DIR"

if [ ! -f go.mod ]; then
	echo "install: go.mod not found; run this script from the tokenmaxing repository" >&2
	exit 1
fi

GO=${GO:-go}
if ! command -v "$GO" >/dev/null 2>&1; then
	echo "install: $GO not found; install Go 1.25.8+ from https://go.dev/dl/" >&2
	exit 1
fi

MODULE=$("$GO" list -m 2>/dev/null || echo "github.com/rLukoyanov/tokenmaxing")
VERSION=$(git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT=$(git rev-parse --short HEAD 2>/dev/null || echo none)
DATE=$(date -u +%Y-%m-%dT%H:%M:%SZ)

mkdir -p "$PREFIX"
TMP="$PREFIX/.$PROG.$$"
trap 'rm -f "$TMP"' 0 1 2 15

echo "Building $PROG..."
"$GO" build -trimpath \
	-ldflags "-s -w -X $MODULE/cmd.version=$VERSION -X $MODULE/cmd.commit=$COMMIT -X $MODULE/cmd.date=$DATE" \
	-o "$TMP" .
chmod 0755 "$TMP"
mv -f "$TMP" "$PREFIX/$PROG"
trap - 0 1 2 15

echo "Installed $PREFIX/$PROG"

if command -v deno >/dev/null 2>&1; then
	echo "Deno: $(deno --version | head -n 1)"
else
	echo "warning: deno not found; tokenmaxing needs Deno 2.x to run execute." >&2
	echo "  macOS: brew install deno" >&2
	echo "  Linux: curl -fsSL https://deno.land/install.sh | sh" >&2
fi

if [ "$ADD_TO_PATH" -eq 0 ]; then
	echo
	echo "PATH not modified (--no-path). To use $PROG now:"
	echo "  export PATH=\"$PREFIX:\$PATH\""
elif case ":$PATH:" in *":$PREFIX:"*) true ;; *) false ;; esac; then
	echo "$PREFIX is already on PATH"
else
	SHELL_NAME=$(basename "${SHELL:-sh}")
	PROFILE=
	FISH=0
	case "$SHELL_NAME" in
	zsh)
		PROFILE="$HOME/.zshrc"
		;;
	bash)
		if [ "$(uname -s 2>/dev/null || true)" = "Darwin" ] && [ -f "$HOME/.bash_profile" ]; then
			PROFILE="$HOME/.bash_profile"
		elif [ -f "$HOME/.bashrc" ]; then
			PROFILE="$HOME/.bashrc"
		else
			PROFILE="$HOME/.bash_profile"
		fi
		;;
	fish)
		PROFILE="${XDG_CONFIG_HOME:-$HOME/.config}/fish/config.fish"
		FISH=1
		;;
	*)
		PROFILE="$HOME/.profile"
		;;
	esac

	MARKER="# Added by tokenmaxing install: $PREFIX"
	if [ -f "$PROFILE" ] && grep -F "$MARKER" "$PROFILE" >/dev/null 2>&1; then
		echo "PATH entry already present in $PROFILE"
	else
		mkdir -p "$(dirname "$PROFILE")"
		{
			echo ""
			echo "$MARKER"
			if [ "$FISH" -eq 1 ]; then
				echo "fish_add_path \"$PREFIX\""
			else
				echo "case \":\$PATH:\" in"
				echo "  *\":$PREFIX:\"*) ;;"
				echo "  *) export PATH=\"$PREFIX:\$PATH\" ;;"
				echo "esac"
			fi
		} >>"$PROFILE"
		echo "Added $PREFIX to PATH in $PROFILE"
	fi

	echo "Restart your shell, or run now:"
	if [ "$FISH" -eq 1 ]; then
		echo "  fish_add_path \"$PREFIX\""
	else
		echo "  export PATH=\"$PREFIX:\$PATH\""
	fi
fi

echo
"$PREFIX/$PROG" version
