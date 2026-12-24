package testkit

import "github.com/18cygnus/hostwatch/internal/netguard"

func Guard() *netguard.Guard { return netguard.PermitLoopback() }
