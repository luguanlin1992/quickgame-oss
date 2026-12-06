package wsorigin

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// Preview 允许同源连接、本机预览和没有 Origin 的原生客户端。
func Preview(req *http.Request) bool {
	origin := req.Header.Get("Origin")
	if origin == "" {
		return true
	}
	host, _, err := net.SplitHostPort(req.Host)
	if err != nil {
		host = req.Host
	}
	// Cocos Creator 内嵌预览从 packages://scene 发起握手。
	if origin == "packages://scene" {
		peer, _, err := net.SplitHostPort(req.RemoteAddr)
		ip := net.ParseIP(peer)
		return err == nil && ip != nil && ip.IsLoopback() && isLoopback(host)
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return false
	}
	if strings.EqualFold(u.Host, req.Host) {
		return true
	}
	return isLoopback(host) && isLoopback(u.Hostname())
}
func isLoopback(host string) bool {
	return strings.EqualFold(host, "localhost") || (net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback())
}
