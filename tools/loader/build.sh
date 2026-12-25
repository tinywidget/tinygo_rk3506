#!/bin/sh
# Rebuilds cmd/run/loader.bin from tools/loader/loader.s.
set -eu
cd "$(dirname "$0")/../.."
mkdir -p build
tinygo clang --target=armv7a-none-eabi -c tools/loader/loader.s -o build/loader.o
tinygo ld.lld --oformat=binary -Ttext=0x03000000 build/loader.o -o cmd/run/loader.bin
ls -l cmd/run/loader.bin
