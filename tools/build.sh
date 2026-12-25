#!/bin/sh
# usage: tools/build.sh <a7virt|rk3506> <package> ; writes build/<package>-<target>.elf (and .bin)
set -eu
here=$(cd "$(dirname "$0")/.." && pwd)
root="$here/build/tinygoroot"
[ -d "$root" ] || "$here/tools/mkroot.sh" >/dev/null
out="$here/build/$(basename "$2")-$1"
cd "$here"
TINYGOROOT="$root" tinygo build -target="$root/targets/$1.json" -o "$out.elf" "$2"
if [ "$1" = rk3506 ]; then TINYGOROOT="$root" tinygo build -target="$root/targets/$1.json" -o "$out.bin" "$2"; fi
ls -l "$out".*
