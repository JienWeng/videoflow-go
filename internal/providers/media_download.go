package providers

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// CustomEndpointsEnabled reports whether opt-in custom provider endpoints and URL overrides are enabled.
func CustomEndpointsEnabled() bool {
	v := strings.TrimSpace(os.Getenv("VIDEOFLOW_ALLOW_CUSTOM_ENDPOINTS"))
	return v == "1" || strings.EqualFold(v, "true")
}

// HostAllowedPrivate reports whether host matches an entry in VIDEOFLOW_ALLOWED_PRIVATE_HOSTS
// (exact hostname or CIDR) while VIDEOFLOW_ALLOW_CUSTOM_ENDPOINTS is enabled.
func HostAllowedPrivate(host string) bool {
	if !CustomEndpointsEnabled() {
		return false
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(host)
	for _, entry := range strings.Split(os.Getenv("VIDEOFLOW_ALLOWED_PRIVATE_HOSTS"), ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.EqualFold(entry, host) {
			return true
		}
		if _, cidr, err := net.ParseCIDR(entry); err == nil && ip != nil && cidr.Contains(ip) {
			return true
		}
	}
	return false
}

// ValidEndpointURL validates an HTTP/HTTPS API base URL for custom/self-hosted providers.
func ValidEndpointURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	host := u.Hostname()
	switch u.Scheme {
	case "https":
		if ip := net.ParseIP(host); ip != nil && !publicIP(ip) {
			return HostAllowedPrivate(host) || (CustomEndpointsEnabled() && ip.IsLoopback())
		}
		return true
	case "http":
		if !CustomEndpointsEnabled() {
			return false
		}
		if strings.EqualFold(host, "localhost") {
			return true
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return true
		}
		return HostAllowedPrivate(host)
	default:
		return false
	}
}

// DownloadReference fetches public reference material without credentials or local-network access.
func DownloadReference(ctx context.Context, raw string, limit int64) ([]byte, error) {
	return publicMedia(ctx, raw, limit)
}

// Remote output URLs never receive provider credentials and cannot reach local services.
// Explicit loopback mock API bases are allowed only by constructor-injected test clients.
func publicMedia(ctx context.Context, raw string, limit int64, apiBase ...string) ([]byte, error) {
	allowLocal := false
	allowBasePrivate := false
	baseHost := ""
	if len(apiBase) > 0 {
		base, err := url.Parse(apiBase[0])
		if err == nil {
			baseHost = base.Hostname()
			if base.Scheme == "http" && net.ParseIP(baseHost).IsLoopback() {
				allowLocal = true
			} else if CustomEndpointsEnabled() && HostAllowedPrivate(baseHost) {
				allowBasePrivate = true
			}
		}
	}
	isAllowedPrivate := func(host string) bool {
		return HostAllowedPrivate(host) || (allowBasePrivate && strings.EqualFold(host, baseHost))
	}
	validate := func(raw string) error {
		u, err := url.Parse(raw)
		if err != nil || u.User != nil || u.Hostname() == "" || u.Fragment != "" {
			return fmt.Errorf("provider returned an invalid media URL")
		}
		hostOK := isAllowedPrivate(u.Hostname())
		if u.Scheme != "https" && !((allowLocal || hostOK) && u.Scheme == "http") {
			return fmt.Errorf("provider returned an invalid media URL")
		}
		if !allowLocal && !hostOK {
			if ip := net.ParseIP(u.Hostname()); ip != nil && !publicIP(ip) {
				return fmt.Errorf("provider returned a private media URL")
			}
		}
		return nil
	}
	if err := validate(raw); err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if !allowLocal {
		transport.Proxy = nil
		transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("cannot resolve media host")
			}
			hostOK := isAllowedPrivate(host)
			for _, ip := range ips {
				if !publicIP(ip.IP) && !hostOK {
					return nil, fmt.Errorf("media host resolves to a private address")
				}
			}
			dialer := &net.Dialer{Timeout: 30 * time.Second}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
		}
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 2 * time.Minute, Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("too many media redirects")
		}
		return validate(req.URL.String())
	}}
	req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid media request")
	}
	// Some hosts (e.g. Wikimedia) refuse Go's default client name; send a generic one.
	req.Header.Set("User-Agent", "VideoFlow/1.0 (media reference fetch)")
	req.Header.Set("Accept", "image/*,video/*,text/html;q=0.8,*/*;q=0.5")
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("media download failed")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("media download HTTP %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("media download too large")
	}
	return data, nil
}
func publicIP(ip net.IP) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	if v4 := ip.To4(); v4 != nil && v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
		return false
	}
	return !strings.HasPrefix(ip.String(), "2001:db8:")
}
