// Package netx names socket errors the way Node did (ECONNREFUSED, EADDRINUSE and so on) on Linux
// and Windows alike.
package netx

import (
	"errors"
	"net"
	"syscall"
)

// Code returns the Node-style code for a socket or DNS error, or "".
func Code(err error) string {
	var dns *net.DNSError
	if errors.As(err, &dns) {
		if dns.IsNotFound {
			return "ENOTFOUND"
		}
		return "EAI_AGAIN"
	}
	var se syscall.Errno
	if !errors.As(err, &se) {
		return ""
	}
	return errnoName(se)
}
