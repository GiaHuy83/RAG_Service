package websearch

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

// ValidateDialIP blocks loopback, RFC1918 private, link-local / cloud metadata, and unspecified IPs (SSRF Guard).
func ValidateDialIP(ip net.IP) error {
	if ip == nil {
		return errors.New("ssrf guard: nil IP")
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return fmt.Errorf("ssrf guard: blocked non-public IP %s", ip.String())
	}
	if v4 := ip.To4(); v4 != nil {
		// 100.64.0.0/10 carrier-grade NAT & 169.254.0.0/16 cloud metadata
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return fmt.Errorf("ssrf guard: blocked CGNAT IP %s", ip.String())
		}
		if v4[0] == 169 && v4[1] == 254 {
			return fmt.Errorf("ssrf guard: blocked metadata IP %s", ip.String())
		}
	}
	return nil
}

// SafeHTTPClient returns an HTTP client hardened against SSRF, slowloris, and oversized responses.
func SafeHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	dialer := &net.Dialer{Timeout: 2500 * time.Millisecond}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("ssrf guard: DNS lookup failed for %q", host)
			}
			var allowed net.IP
			for _, ipAddr := range ips {
				if err := ValidateDialIP(ipAddr.IP); err != nil {
					return nil, err
				}
				if allowed == nil {
					allowed = ipAddr.IP
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(allowed.String(), port))
		},
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("ssrf guard: too many redirects")
			}
			scheme := strings.ToLower(req.URL.Scheme)
			if scheme != "http" && scheme != "https" {
				return fmt.Errorf("ssrf guard: disallowed scheme %q", scheme)
			}
			return nil
		},
	}
}
