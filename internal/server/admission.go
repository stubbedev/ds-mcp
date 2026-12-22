package server

import (
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const (
	anyOrigin    = "*"
	headerOrigin = "Origin"

	settingAllowedOrigins = "http.allowed_origins"
)

// admission refuses requests that a web page could have sent through DNS
// rebinding or across origins. This machine is always allowed.
type admission interface {
	refuse(r *http.Request) error
}

func newAdmission(allowed []string) (admission, error) {
	if slices.Contains(allowed, anyOrigin) {
		return openAdmission{}, nil
	}
	origins := make(listedAdmission, len(allowed))
	for i, text := range allowed {
		parsed, err := parseOrigin(text)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", settingAllowedOrigins, err)
		}
		origins[i] = parsed
	}
	return origins, nil
}

type openAdmission struct{}

func (openAdmission) refuse(*http.Request) error { return nil }

type listedAdmission []origin

func (l listedAdmission) refuse(r *http.Request) error {
	if !l.allowsHost(r.Host) {
		return fmt.Errorf("host %q is not allowed", r.Host)
	}
	switch sent := r.Header.Values(headerOrigin); len(sent) {
	case 0:
		return nil
	case 1:
		if parsed, err := parseOrigin(sent[0]); err == nil && l.allowsOrigin(parsed) {
			return nil
		}
		return fmt.Errorf("origin %q is not allowed", sent[0])
	default:
		return fmt.Errorf("%d %s headers were sent", len(sent), headerOrigin)
	}
}

func (l listedAdmission) allowsHost(header string) bool {
	host, err := parseAuthority(header)
	if err != nil {
		return false
	}
	return host.local() || slices.ContainsFunc(l, func(o origin) bool {
		return o.name == host.name && (o.port == "" || o.port == host.port)
	})
}

func (l listedAdmission) allowsOrigin(sent origin) bool {
	return sent.local() || slices.Contains(l, sent)
}

type authority struct{ name, port string }

func (a authority) local() bool {
	if a.name == config.Localhost {
		return true
	}
	ip, err := netip.ParseAddr(a.name)
	return err == nil && ip.IsLoopback()
}

func parseAuthority(text string) (authority, error) {
	parsed, err := url.Parse((&url.URL{Host: text}).String())
	if err != nil {
		return authority{}, fmt.Errorf("parse host %q: %w", text, err)
	}
	if parsed.Hostname() == "" || parsed.Host != text {
		return authority{}, fmt.Errorf("%q is not a host with an optional port", text)
	}
	return authorityOf(parsed), nil
}

func authorityOf(u *url.URL) authority {
	return authority{name: strings.ToLower(u.Hostname()), port: u.Port()}
}

type origin struct {
	scheme string
	authority
}

func parseOrigin(text string) (origin, error) {
	parsed, err := url.Parse(text)
	if err != nil {
		return origin{}, fmt.Errorf("parse origin %q: %w", text, err)
	}
	if parsed.Scheme == "" || parsed.Hostname() == "" || !strings.EqualFold((&url.URL{Scheme: parsed.Scheme, Host: parsed.Host}).String(), text) {
		return origin{}, fmt.Errorf("%q is not an origin such as https://app.example", text)
	}
	return origin{scheme: parsed.Scheme, authority: authorityOf(parsed)}, nil
}
