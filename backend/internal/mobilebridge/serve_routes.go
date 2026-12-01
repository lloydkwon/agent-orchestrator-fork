package mobilebridge

import (
	"cmp"
	"context"
	"encoding/json"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// serveRouteCacheTTL bounds how stale the advertised `tailscale serve` routes
// may be. The phone refreshes its endpoint list about once a minute and the
// remote-host address publisher reads the same list every 30 seconds, so the
// CLI runs at most once per this window however often the list is read.
const serveRouteCacheTTL = 30 * time.Second

// TailscaleServeRoute is one HTTPS site `tailscale serve` publishes on this
// node, together with the local plain-HTTP port it forwards to.
type TailscaleServeRoute struct {
	// Host is the node's MagicDNS name, with no trailing dot.
	Host string
	// Port is the HTTPS port the tailnet reaches the site on.
	Port int
	// TargetPort is the loopback port the site's root handler forwards to.
	TargetPort int
}

// ServeRouteCache reads `tailscale serve status --json` at most once per
// serveRouteCacheTTL. The zero value is ready to use and runs the real CLI.
type ServeRouteCache struct {
	// Run is the CLI runner; nil means the real tailscale binary.
	Run TailscaleRunner
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	// mu is held across the CLI call, so concurrent readers of an expired
	// cache wait for one call instead of each starting their own.
	mu        sync.Mutex
	fetched   bool
	fetchedAt time.Time
	routes    []TailscaleServeRoute
}

// Routes reports the HTTPS sites serve forwards to a loopback HTTP port. A
// missing binary, a failed call, or unreadable output yields nil, and that
// answer is cached like any other so a node without tailscale does not spawn a
// failing process on every call.
func (c *ServeRouteCache) Routes(ctx context.Context) []TailscaleServeRoute {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fetched {
		if age := c.now().Sub(c.fetchedAt); age >= 0 && age < serveRouteCacheTTL {
			return slices.Clone(c.routes)
		}
	}
	c.routes = c.fetch(ctx)
	c.fetched, c.fetchedAt = true, c.now()
	return slices.Clone(c.routes)
}

func (c *ServeRouteCache) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *ServeRouteCache) fetch(ctx context.Context) []TailscaleServeRoute {
	ctx, cancel := context.WithTimeout(ctx, tailscaleTimeout)
	defer cancel()
	run := c.Run
	if run == nil {
		run = execTailscale
	}
	out, err := run(ctx, "serve", "status", "--json")
	if err != nil {
		return nil
	}
	return parseServeRoutes(out)
}

// parseServeRoutes picks, out of `tailscale serve status --json`, every site
// a phone could use to reach a local HTTP server: the port is served as HTTPS,
// and the root handler proxies to a loopback port without rewriting the path.
// Anything else — a unix socket, a TLS backend, another machine, a handler
// mounted below "/", static files — cannot carry the bridge's API and is
// skipped. The result is sorted by port so repeated reads compare equal.
func parseServeRoutes(out []byte) []TailscaleServeRoute {
	var parsed struct {
		TCP map[string]struct {
			HTTPS bool `json:"HTTPS"`
		} `json:"TCP"`
		Web map[string]struct {
			Handlers map[string]struct {
				Proxy string `json:"Proxy"`
			} `json:"Handlers"`
		} `json:"Web"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return nil
	}
	var routes []TailscaleServeRoute
	for hostPort, site := range parsed.Web {
		host, portText, err := net.SplitHostPort(hostPort)
		if err != nil || !parsed.TCP[portText].HTTPS {
			continue
		}
		port, ok := parsePort(portText)
		host = strings.TrimSuffix(host, ".")
		if !ok || host == "" {
			continue
		}
		root, ok := site.Handlers["/"]
		if !ok {
			continue
		}
		target, ok := loopbackHTTPPort(root.Proxy)
		if !ok {
			continue
		}
		routes = append(routes, TailscaleServeRoute{Host: host, Port: port, TargetPort: target})
	}
	slices.SortFunc(routes, func(a, b TailscaleServeRoute) int {
		return cmp.Or(cmp.Compare(a.Port, b.Port), strings.Compare(a.Host, b.Host))
	})
	return routes
}

// loopbackHTTPPort reports the port a serve proxy target reaches on this
// machine over plain HTTP. It accepts the spellings `tailscale serve` takes:
// "http://127.0.0.1:3011", "http://localhost:3011", "localhost:3011", and a
// bare "3011".
func loopbackHTTPPort(proxy string) (int, bool) {
	proxy = strings.TrimSpace(proxy)
	if port, ok := parsePort(proxy); ok {
		return port, true
	}
	if !strings.Contains(proxy, "://") {
		host, portText, err := net.SplitHostPort(proxy)
		if err != nil || !isLoopbackName(host) {
			return 0, false
		}
		return parsePort(portText)
	}
	u, err := url.Parse(proxy)
	if err != nil || u.Scheme != "http" || !isLoopbackName(u.Hostname()) {
		return 0, false
	}
	if u.Path != "" && u.Path != "/" {
		return 0, false
	}
	return parsePort(u.Port())
}

func isLoopbackName(host string) bool {
	return host == "127.0.0.1" || strings.EqualFold(host, "localhost")
}

// parsePort reads a decimal TCP port, rejecting anything outside 1–65535.
func parsePort(s string) (int, bool) {
	port, err := strconv.Atoi(s)
	if err != nil || port < 1 || port > 65535 {
		return 0, false
	}
	return port, true
}
