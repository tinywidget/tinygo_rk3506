// Command crash checks that a bad memory access is reported.
package main

import "unsafe"

func main() {
	println("reading a bad address")
	println(*(*uint32)(unsafe.Pointer(uintptr(0x10))))
}
