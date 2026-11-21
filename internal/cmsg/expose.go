package cmsg

import "github.com/xtaci/xlib-go/net/netip"

func BuildControlMessage(laddr netip.AddrInterface) *[]byte {
	return buildControlMessage(laddr)
}
