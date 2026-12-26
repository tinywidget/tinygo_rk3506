// SPDX-License-Identifier: GPL-2.0-only

//go:build !tinygo

package wifinet

func register(*Link) {} // only TinyGo's net package can use other devices
