package websearch

import (
	"context"
	"fmt"
	"net/netip"
)

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

// GuardPublicIP rejects loopback, private, link-local, CGNAT, unspecified,
// and multicast IP addresses to prevent SSRF.
func GuardPublicIP(_ context.Context, ip netip.Addr) error {
	if !ip.IsValid() {
		return fmt.Errorf("拒绝访问无效地址")
	}
	ip = ip.Unmap()
	switch {
	case ip.IsLoopback():
		return fmt.Errorf("拒绝访问回环地址：%s", ip)
	case ip.IsPrivate():
		return fmt.Errorf("拒绝访问内网地址：%s", ip)
	case ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast():
		return fmt.Errorf("拒绝访问链路本地地址：%s", ip)
	case cgnatPrefix.Contains(ip):
		return fmt.Errorf("拒绝访问保留地址：%s", ip)
	case ip.IsUnspecified():
		return fmt.Errorf("拒绝访问未指定地址：%s", ip)
	case ip.IsMulticast():
		return fmt.Errorf("拒绝访问组播地址：%s", ip)
	default:
		return nil
	}
}
