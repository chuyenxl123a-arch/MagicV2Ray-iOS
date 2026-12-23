package magicbridge

import (
	"fmt"
	"net"
	"strings"
)

func normalizeLoopback(hostPort string) string {
	h, p, err := net.SplitHostPort(hostPort)
	if err != nil {
		return hostPort
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return net.JoinHostPort("127.0.0.1", p)
	}
	return hostPort
}

func addrText() string {
	var b strings.Builder
	list, _ := net.Interfaces()
	for _, i := range list {
		if i.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			ip, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			family, scope := "inet", "global"
			if ip.IP.To4() == nil {
				family = "inet6"
			}
			if ip.IP.IsLoopback() {
				scope = "host"
			} else if ip.IP.IsLinkLocalUnicast() {
				scope = "link"
			}
			fmt.Fprintf(&b, "%d: %s    %s %s scope %s\n", i.Index, strings.ReplaceAll(i.Name, " ", "_"), family, ip, scope)
		}
	}
	return b.String()
}
