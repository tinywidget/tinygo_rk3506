#!/bin/sh
# Downloads AICSemi's firmware for the Wi-Fi chip into aic8800/firmware. It
# isn't in this repository because its license terms aren't clear.
set -eu
cd "$(dirname "$0")/../aic8800/firmware"
from=https://raw.githubusercontent.com/radxa-pkg/aic8800/d0b8883ce132d1d80b81ba1677a62ddf1f1d2cd9/src/USB/driver_fw/fw/aic8800DC
get() {
	if ! echo "$2  $1" | sha256sum -c --status 2>/dev/null; then
		curl -sSfL -m 60 -o "$1.part" "$from/$1"
		echo "$2  $1.part" | sha256sum -c --quiet
		mv "$1.part" "$1"
	fi
	echo "$1"
}
get fmacfw_patch_8800dc_u02.bin 7df85a59e397fa6c8e15ff9e255e0d7902b4b7939b408066bc5af4ea4d5cee31
get fmacfw_patch_tbl_8800dc_u02.bin 42465d1e755728a3c6b46ac3527c631af4a089c30d691401ea0dc3845ae4a982
get fmacfw_calib_8800dc_u02.bin 1e485503e232c83d2149d7ec80563ed391b3cca9370cfabda40c9f06744e0daa
