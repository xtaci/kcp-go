package cmsg

import "github.com/xtaci/xlib-go/net/netip"

// BuildControlMessage builds the send control message for a local interface.
func BuildControlMessage(laddr netip.AddrInterface) *[]byte {
	return buildControlMessage(laddr)
}
