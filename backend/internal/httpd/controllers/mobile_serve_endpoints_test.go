package controllers

import (
	"path/filepath"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/mobilebridge"
)

// serveRoutesStub stands in for `tailscale serve status --json` and counts how
// often the bridge asked.
type serveRoutesStub struct {
	routes []mobilebridge.TailscaleServeRoute
	calls  int
}

func (s *serveRoutesStub) list() []mobilebridge.TailscaleServeRoute {
	s.calls++
	return s.routes
}

func serveEndpointsBridge(t *testing.T, running bool, stub *serveRoutesStub) *BridgeService {
	t.Helper()
	return &BridgeService{
		LAN:                &fakeLAN{running: running},
		ConfigPath:         filepath.Join(t.TempDir(), "mobile", "config.json"),
		DefaultPort:        3011,
		PickLANHosts:       func() []string { return []string{"192.168.1.42"} },
		PickTailscaleHosts: func() []string { return []string{"100.72.46.7"} },
		ServeRoutes:        stub.list,
	}
}

// Found on an iPhone after an auto-update restarted the daemon: the phone only
// ever reached this machine through a hand-made
// `tailscale serve --https=8445 http://127.0.0.1:3011`, but the refresh list
// named no secure tailscale route, so the phone dropped it and went Offline.
func TestAdvertisedEndpointsIncludesTheServeRouteToTheBridge(t *testing.T) {
	stub := &serveRoutesStub{routes: []mobilebridge.TailscaleServeRoute{
		{Host: "machine.tailnet.ts.net", Port: 443, TargetPort: 7317},
		{Host: "machine.tailnet.ts.net", Port: 8445, TargetPort: 3011},
	}}
	b := serveEndpointsBridge(t, true, stub)

	got := b.AdvertisedEndpoints()

	want := []mobilebridge.Endpoint{
		{Kind: mobilebridge.KindLAN, Host: "192.168.1.42", Port: 3011},
		{Kind: mobilebridge.KindTailscale, Host: "100.72.46.7", Port: 3011},
		{Kind: mobilebridge.KindTailscale, Host: "machine.tailnet.ts.net", Port: 8445, Secure: true},
	}
	if len(got) != len(want) {
		t.Fatalf("advertised %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("endpoint %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// Without a matching serve route, or without tailscale at all, the list is
// exactly what it was before serve routes were read.
func TestAdvertisedEndpointsIsUnchangedWithoutAServeRouteToTheBridge(t *testing.T) {
	for _, tt := range []struct {
		name   string
		routes []mobilebridge.TailscaleServeRoute
	}{
		{"no tailscale or a failed CLI", nil},
		{"serve forwards elsewhere", []mobilebridge.TailscaleServeRoute{
			{Host: "machine.tailnet.ts.net", Port: 8443, TargetPort: 7690},
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := serveEndpointsBridge(t, true, &serveRoutesStub{routes: tt.routes})

			got := b.AdvertisedEndpoints()

			want := []mobilebridge.Endpoint{
				{Kind: mobilebridge.KindLAN, Host: "192.168.1.42", Port: 3011},
				{Kind: mobilebridge.KindTailscale, Host: "100.72.46.7", Port: 3011},
			}
			if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
				t.Fatalf("advertised %+v, want %+v", got, want)
			}
		})
	}
}

// Nothing to advertise means nothing to ask tailscale: a bridge that is off,
// or a tunnel-only bridge that deliberately hides every direct route, must not
// run the CLI.
func TestAdvertisedEndpointsDoesNotAskTailscaleWhenNoDirectRouteIsAdvertised(t *testing.T) {
	t.Run("bridge off", func(t *testing.T) {
		stub := &serveRoutesStub{}
		b := serveEndpointsBridge(t, false, stub)

		if got := b.AdvertisedEndpoints(); len(got) != 0 {
			t.Fatalf("advertised %+v while the bridge was off", got)
		}
		if stub.calls != 0 {
			t.Fatalf("asked tailscale %d times while the bridge was off", stub.calls)
		}
	})
	t.Run("tunnel-only", func(t *testing.T) {
		stub := &serveRoutesStub{routes: []mobilebridge.TailscaleServeRoute{
			{Host: "machine.tailnet.ts.net", Port: 8445, TargetPort: 3011},
		}}
		b := serveEndpointsBridge(t, true, stub)
		if err := mobilebridge.Save(b.ConfigPath, mobilebridge.State{Enabled: true, Password: "pw", LoopbackOnly: true}); err != nil {
			t.Fatal(err)
		}

		if got := b.AdvertisedEndpoints(); len(got) != 0 {
			t.Fatalf("tunnel-only bridge advertised %+v", got)
		}
		if stub.calls != 0 {
			t.Fatalf("asked tailscale %d times in tunnel-only mode", stub.calls)
		}
	})
}

// The pairing QR is built from Status, and its size is out of this change's
// scope: the serve route reaches the phone through the refresh list only.
func TestStatusEndpointsLeaveTheServeRouteOut(t *testing.T) {
	stub := &serveRoutesStub{routes: []mobilebridge.TailscaleServeRoute{
		{Host: "machine.tailnet.ts.net", Port: 8445, TargetPort: 3011},
	}}
	b := serveEndpointsBridge(t, true, stub)

	for _, e := range b.Status().Endpoints {
		if e.Kind == mobilebridge.KindTailscale && e.Secure {
			t.Fatalf("status advertised the serve route %+v", e)
		}
	}
	if stub.calls != 0 {
		t.Fatalf("status asked tailscale serve %d times", stub.calls)
	}
}
