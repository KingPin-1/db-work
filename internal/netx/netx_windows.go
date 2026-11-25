//go:build windows

package netx

import "syscall"

// Winsock error numbers; Go's syscall package names only a few of them.
func errnoName(e syscall.Errno) string {
	switch e {
	case 10061:
		return "ECONNREFUSED"
	case 10054, 10053:
		return "ECONNRESET"
	case 10065:
		return "EHOSTUNREACH"
	case 10060:
		return "ETIMEDOUT"
	case 10051:
		return "ENETUNREACH"
	case 10048:
		return "EADDRINUSE"
	case 10049:
		return "EADDRNOTAVAIL"
	case 10013:
		return "EACCES"
	case syscall.EPIPE:
		return "EPIPE"
	}
	return ""
}
