#!/bin/sh
# usage: tools/build.sh <a7virt|rk3506> <folder of the package> [tinygo flags]
# Writes build/<folder>-<target>.elf. The package can be in another
# module. Optimizes for speed; -opt=z after the folder makes it small.
set -eu
here=$(cd "$(dirname "$0")/.." && pwd)
root="$here/build/tinygoroot"
[ -d "$root" ] || "$here/tools/mkroot.sh" >/dev/null
target=$1
cd "$2"
shift 2
out="$here/build/$(basename "$PWD")-$target"
TINYGOROOT="$root" tinygo build -target="$root/targets/$target.json" -opt=2 -o "$out.elf" "$@" .
ls -l "$out.elf"
