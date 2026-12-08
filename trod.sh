#!/bin/sh
# Installs or upgrades trod. Piped into sh, it downloads the latest release:
#   curl -fsSL https://trod.sh/install | sh
# Run as a file, it installs from the folder it is in when that is a release
# folder, such as one copied onto a USB key, or a copy of the source code.
# Usage: sh trod.sh [bash] [zsh] [fish] [--to DIR]

# The work is in a function, so that a download of this file that broke off
# runs nothing.
install_trod() {
  set -e
  releases=${TROD_RELEASES:-https://github.com/p-nordmann/trod/releases/latest/download}
  case "$(uname -s)-$(uname -m)" in
    Linux-x86_64) platform=linux-amd64 ;;
    Linux-aarch64 | Linux-arm64) platform=linux-arm64 ;;
    Darwin-arm64) platform=darwin-arm64 ;;
    *) platform=unknown ;;
  esac
  here=
  if [ -f "$0" ]; then here=$(cd "$(dirname "$0")" && pwd); fi
  if [ ! -f "$here/trod-$platform" ] && [ ! -f "$here/go.mod" ]; then here=; fi

  download() {
    if command -v curl > /dev/null; then
      curl -fsSL "$1" -o "$2"
    elif command -v wget > /dev/null; then
      wget -q "$1" -O "$2" || { echo "trod: cannot download $1" >&2; exit 1; }
    else
      echo "trod: downloading trod needs curl or wget" >&2
      exit 1
    fi
  }

  # USB keys are often mounted without permission to run programs, so trod
  # runs from a copy, with the recipes next to it.
  work=$(mktemp -d "${TMPDIR:-/tmp}/trod-install.XXXXXX")
  trap 'rm -rf "$work"' EXIT
  if [ -n "$here" ] && [ -f "$here/trod-$platform" ]; then
    cp "$here/trod-$platform" "$work/trod"
  elif [ -n "$here" ]; then
    if ! command -v go > /dev/null; then
      echo "trod: building trod from the source in $here needs Go 1.26 or newer" >&2
      exit 1
    fi
    echo "Building trod..."
    (cd "$here" && CGO_ENABLED=0 go build -o "$work/trod" .)
  elif [ "$platform" != unknown ]; then
    echo "Downloading trod..."
    download "$releases/trod-$platform" "$work/trod"
    download "$releases/recipes.tar.gz" "$work/recipes.tar.gz"
  else
    echo "trod: there is no trod for $(uname -s) $(uname -m)" >&2
    exit 1
  fi
  chmod 755 "$work/trod"
  if [ -n "$here" ] && [ -d "$here/recipes" ]; then
    cp -R "$here/recipes" "$work/recipes"
  elif [ -n "$here" ] && [ -f "$here/recipes.tar.gz" ]; then
    cp "$here/recipes.tar.gz" "$work/recipes.tar.gz"
  fi
  if [ -f "$work/recipes.tar.gz" ]; then
    mkdir "$work/recipes"
    tar xzf "$work/recipes.tar.gz" -C "$work/recipes"
  fi
  "$work/trod" install "$@"
}

install_trod "$@"
