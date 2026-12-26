// SPDX-License-Identifier: GPL-2.0-only

//go:build tinygo

package wifinet

import "github.com/soypat/lneto/x/netdev"

func register(l *Link) { netdev.UseNetdev(l) }
