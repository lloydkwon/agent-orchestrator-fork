package mobilebridge

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

// serveStatusManySitesJSON is shaped like a real node that runs several
// `tailscale serve` sites at once (names are placeholders): AO's own secure
// pairing on :443, an unrelated app on :8443, a unix-socket site on :8444, and
// the hand-made `--https=8445 http://127.0.0.1:3011` route a phone uses to
// reach the Connect Mobile bridge.
const serveStatusManySitesJSON = `{
  "TCP": {
    "443": {"HTTPS": true},
    "8443": {"HTTPS": true},
    "8444": {"HTTPS": true},
    "8445": {"HTTPS": true}
  },
  "Web": {
    "machine.tailnet.ts.net:443": {"Handlers": {"/": {"Proxy": "http://127.0.0.1:7317"}}},
    "machine.tailnet.ts.net:8443": {"Handlers": {"/": {"Proxy": "http://127.0.0.1:7690"}}},
    "machine.tailnet.ts.net:8444": {"Handlers": {"/": {"Proxy": "unix:/tmp/phone.sock"}}},
    "machine.tailnet.ts.net:8445": {"Handlers": {"/": {"Proxy": "http://127.0.0.1:3011"}}}
  }
}`

// serveStatusFor builds a one-site serve status whose root handler proxies to
// proxy, with the port's TCP entry described by tcp.
func serveStatusFor(tcp, proxy string) string {
	return `{"TCP":{"8445":` + tcp + `},"Web":{"machine.tailnet.ts.net:8445":{"Handlers":{"/":{"Proxy":"` + proxy + `"}}}}}`
}

func TestParseServeRoutesReadsEveryLoopbackHTTPSSite(t *testing.T) {
	got := parseServeRoutes([]byte(serveStatusManySitesJSON))
	want := []TailscaleServeRoute{
		{Host: "machine.tailnet.ts.net", Port: 443, TargetPort: 7317},
		{Host: "machine.tailnet.ts.net", Port: 8443, TargetPort: 7690},
		{Host: "machine.tailnet.ts.net", Port: 8445, TargetPort: 3011},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("routes = %+v\nwant     %+v", got, want)
	}
}

// The issue names three spellings of "this machine's port 3011": tailscale
// stores the expanded URL, but older nodes and hand-edited configs carry the
// short forms too.
func TestParseServeRoutesAcceptsEveryLoopbackSpelling(t *testing.T) {
	for _, proxy := range []string{
		"http://127.0.0.1:3011",
		"http://localhost:3011",
		"http://127.0.0.1:3011/",
		"HTTP://LOCALHOST:3011",
		"3011",
		"localhost:3011",
		"127.0.0.1:3011",
	} {
		t.Run(proxy, func(t *testing.T) {
			got := parseServeRoutes([]byte(serveStatusFor(`{"HTTPS":true}`, proxy)))
			want := []TailscaleServeRoute{{Host: "machine.tailnet.ts.net", Port: 8445, TargetPort: 3011}}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("routes = %+v, want %+v", got, want)
			}
		})
	}
}

// Each of these is a serve site a phone cannot use to reach the bridge's API,
// so advertising it would only add a probe that always fails.
func TestParseServeRoutesSkipsSitesThatCannotCarryTheBridge(t *testing.T) {
	for _, tt := range []struct {
		name   string
		status string
	}{
		{"unix socket target", serveStatusFor(`{"HTTPS":true}`, "unix:/tmp/phone.sock")},
		{"TLS backend", serveStatusFor(`{"HTTPS":true}`, "https+insecure://127.0.0.1:3011")},
		{"https backend", serveStatusFor(`{"HTTPS":true}`, "https://127.0.0.1:3011")},
		{"another machine", serveStatusFor(`{"HTTPS":true}`, "http://192.0.2.10:3011")},
		{"rewritten path", serveStatusFor(`{"HTTPS":true}`, "http://127.0.0.1:3011/base")},
		{"no port", serveStatusFor(`{"HTTPS":true}`, "http://127.0.0.1")},
		{"port out of range", serveStatusFor(`{"HTTPS":true}`, "http://127.0.0.1:70000")},
		{"empty proxy", serveStatusFor(`{"HTTPS":true}`, "")},
		{"plain HTTP serve", serveStatusFor(`{"HTTP":true}`, "http://127.0.0.1:3011")},
		{"raw TCP forward", serveStatusFor(`{"TCPForward":"127.0.0.1:3011"}`, "http://127.0.0.1:3011")},
		{
			"no TCP entry for the port",
			`{"Web":{"machine.tailnet.ts.net:8445":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:3011"}}}}}`,
		},
		{
			"handler mounted below the root",
			`{"TCP":{"8445":{"HTTPS":true}},"Web":{"machine.tailnet.ts.net:8445":{"Handlers":{"/api":{"Proxy":"http://127.0.0.1:3011"}}}}}`,
		},
		{
			"static files, not a proxy",
			`{"TCP":{"8445":{"HTTPS":true}},"Web":{"machine.tailnet.ts.net:8445":{"Handlers":{"/":{"Path":"/srv/www"}}}}}`,
		},
		{
			"site key without a port",
			`{"TCP":{"8445":{"HTTPS":true}},"Web":{"machine.tailnet.ts.net":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:3011"}}}}}`,
		},
		{"nothing served", `{}`},
		{"malformed output", `not json`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseServeRoutes([]byte(tt.status)); len(got) != 0 {
				t.Fatalf("routes = %+v, want none", got)
			}
		})
	}
}

// fakeServeCLI counts `tailscale serve status --json` calls and records the
// deadline each one was given.
type fakeServeCLI struct {
	calls     [][]string
	deadlines []time.Duration
	out       string
	err       error
}

func (f *fakeServeCLI) run(ctx context.Context, args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	if deadline, ok := ctx.Deadline(); ok {
		f.deadlines = append(f.deadlines, time.Until(deadline))
	} else {
		f.deadlines = append(f.deadlines, 0)
	}
	return []byte(f.out), f.err
}

// fakeClock is a settable clock for the cache.
type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }

// The phone refreshes its endpoint list about once a minute and the remote-host
// publisher reads the same list every 30 seconds, so the CLI must not run on
// every call.
func TestServeRouteCacheRunsTheCLIOncePerTTL(t *testing.T) {
	cli := &fakeServeCLI{out: serveStatusManySitesJSON}
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	cache := &ServeRouteCache{Run: cli.run, Now: clock.Now}

	first := cache.Routes(context.Background())
	clock.now = clock.now.Add(serveRouteCacheTTL - time.Second)
	second := cache.Routes(context.Background())

	if len(cli.calls) != 1 {
		t.Fatalf("CLI ran %d times within the TTL, want 1", len(cli.calls))
	}
	if got := strings.Join(cli.calls[0], " "); got != "serve status --json" {
		t.Fatalf("argv = %q, want %q", got, "serve status --json")
	}
	if len(first) != 3 || !reflect.DeepEqual(first, second) {
		t.Fatalf("cached routes differ: first=%+v second=%+v", first, second)
	}

	clock.now = clock.now.Add(2 * time.Second)
	cache.Routes(context.Background())
	if len(cli.calls) != 2 {
		t.Fatalf("CLI ran %d times after the TTL expired, want 2", len(cli.calls))
	}
}

// A node without tailscale (or with tailscaled down) must not spawn a failing
// process on every refresh either: a failure is remembered like a success.
func TestServeRouteCacheRemembersAFailure(t *testing.T) {
	for _, tt := range []struct {
		name string
		cli  *fakeServeCLI
	}{
		{"missing binary", &fakeServeCLI{err: exec.ErrNotFound}},
		{"non-zero exit", &fakeServeCLI{err: errors.New("exit status 1")}},
		{"malformed output", &fakeServeCLI{out: "not json"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clock := &fakeClock{now: time.Unix(1_700_000_000, 0)}
			cache := &ServeRouteCache{Run: tt.cli.run, Now: clock.Now}

			if got := cache.Routes(context.Background()); len(got) != 0 {
				t.Fatalf("routes = %+v, want none", got)
			}
			clock.now = clock.now.Add(time.Second)
			if got := cache.Routes(context.Background()); len(got) != 0 {
				t.Fatalf("routes = %+v, want none", got)
			}
			if len(tt.cli.calls) != 1 {
				t.Fatalf("CLI ran %d times, want 1", len(tt.cli.calls))
			}
		})
	}
}

// A wedged tailscaled must not stall the phone's endpoint refresh for longer
// than every other tailscale CLI call is allowed to.
func TestServeRouteCacheBoundsTheCLIAtThreeSeconds(t *testing.T) {
	cli := &fakeServeCLI{out: serveStatusManySitesJSON}
	cache := &ServeRouteCache{Run: cli.run}

	cache.Routes(context.Background())

	if len(cli.deadlines) != 1 {
		t.Fatalf("CLI ran %d times, want 1", len(cli.deadlines))
	}
	if d := cli.deadlines[0]; d <= 2*time.Second || d > 3*time.Second {
		t.Fatalf("CLI deadline = %s, want 3s", d)
	}
}

// Callers append to what they get back; that must never reach the cache.
func TestServeRouteCacheReturnsACopy(t *testing.T) {
	cli := &fakeServeCLI{out: serveStatusManySitesJSON}
	cache := &ServeRouteCache{Run: cli.run}

	got := cache.Routes(context.Background())
	got[0].TargetPort = 1

	if again := cache.Routes(context.Background()); again[0].TargetPort == 1 {
		t.Fatal("a caller's edit reached the cached routes")
	}
}
