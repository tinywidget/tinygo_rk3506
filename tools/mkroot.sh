#!/bin/sh
# Makes build/tinygoroot: the installed TinyGo as links, plus our files.
set -eu
here=$(cd "$(dirname "$0")/.." && pwd)
root=$(tinygo env TINYGOROOT)
want=0.45.0
case "$(tinygo version)" in "tinygo version $want "*) ;; *) echo "these files are for TinyGo $want" >&2; exit 1;; esac
out="$here/build/tinygoroot"
rm -rf "$out"
mkdir -p "$here/build"
cp -rs "$root" "$out"
# Three files only need another build tag.
tag() { rm "$out/$1"; sed "1s/^\/\/go:build \(.*\)/\/\/go:build (\1) $2/" "$root/$1" > "$out/$1"; }
tag src/runtime/arch_arm.go '|| (arm \&\& cortexa)'
tag src/runtime/stdio.go '\&\& !cortexa'
tag src/internal/task/task_stack_arm.go '\&\& !cortexa'
cp -r "$here/tinygo/." "$out/"
echo "$out"
