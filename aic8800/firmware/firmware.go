//go:build rk3506

// Package firmware holds AICSemi's firmware for the AIC8800DC. If building it
// fails because files are missing, run tools/firmware.sh.
package firmware

import _ "embed"

// Patch goes over the program in the chip's ROM, and PatchTable tells where.
// Calibration runs once before that.
var (
	//go:embed fmacfw_patch_8800dc_u02.bin
	Patch []byte
	//go:embed fmacfw_patch_tbl_8800dc_u02.bin
	PatchTable []byte
	//go:embed fmacfw_calib_8800dc_u02.bin
	Calibration []byte
)
