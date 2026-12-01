package pr

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// LADO fork (#63): upstream's stack merge lands every layer up to the PR in
// one provider merge. Each layer asks LADO's merge gate as a plain merge does,
// and the stack merges with the method the gate names for its layers.

const (
	stackLayer1URL = "https://github.com/acme/widgets/pull/1"
	stackLayer2URL = "https://github.com/acme/widgets/pull/2"
)

func ladoMergeStackThrough2(f stackFixture, method string) (StackMergeResult, error) {
	return f.svc.MergeStack(context.Background(), StackMergeRequest{
		PRID: "2", PRURL: stackLayer2URL, ExpectedHeads: headsThrough(1, 2), Method: method,
	})
}

// layerMethods names a method per layer URL.
type layerMethods struct {
	fakeLadoMergeGate
	byURL map[string]ports.SCMMergeMethod
}

func (g *layerMethods) MergeMethod(_ context.Context, pr domain.PullRequest, _ string) (ports.SCMMergeMethod, error) {
	return g.byURL[pr.URL], nil
}

func TestMergeStackAsksTheLadoGateForEveryLayer(t *testing.T) {
	f := newStackFixture(2)
	gate := &fakeLadoMergeGate{}
	f.svc.SetMergeGate(gate)
	got, err := ladoMergeStackThrough2(f, "")
	if err != nil || len(got.Numbers) != 2 || len(f.stacker.merge) != 1 {
		t.Fatalf("got = %#v, err = %v, merge = %#v", got, err, f.stacker.merge)
	}
	want := []string{stackLayer1URL + "@" + headA, stackLayer2URL + "@" + headB}
	if !slices.Equal(gate.asked, want) {
		t.Fatalf("gate asked about %q, want every layer at its head %q", gate.asked, want)
	}
	// The tracked layer is asked about with AO's record, the other one as its
	// host reports it.
	if !slices.Equal(gate.targets, []string{"", "one"}) {
		t.Fatalf("gate targets = %q", gate.targets)
	}
}

func TestMergeStackStopsWhenTheLadoGateRefusesALayer(t *testing.T) {
	f := newStackFixture(2)
	refusal := errors.New("LADO: integration approval required")
	f.svc.SetMergeGate(&fakeLadoMergeGate{err: refusal})
	if _, err := ladoMergeStackThrough2(f, ""); !errors.Is(err, refusal) {
		t.Fatalf("err = %v, want the gate's refusal", err)
	}
	if len(f.stacker.merge) != 0 {
		t.Fatalf("merged %#v past the gate's refusal", f.stacker.merge)
	}
}

func TestMergeStackUsesTheMethodTheLadoGateNames(t *testing.T) {
	for name, tc := range map[string]struct {
		byURL     map[string]ports.SCMMergeMethod
		requested string
		want      ports.SCMMergeMethod
	}{
		"named for one layer": {
			byURL:     map[string]ports.SCMMergeMethod{stackLayer1URL: ports.SCMMergeSquash},
			requested: "merge", want: ports.SCMMergeSquash,
		},
		"named alike for both": {
			byURL:     map[string]ports.SCMMergeMethod{stackLayer1URL: ports.SCMMergeMerge, stackLayer2URL: ports.SCMMergeMerge},
			requested: "squash", want: ports.SCMMergeMerge,
		},
		"no say keeps the request": {requested: "rebase", want: ports.SCMMergeRebase},
	} {
		t.Run(name, func(t *testing.T) {
			f := newStackFixture(2)
			f.svc.SetMergeGate(&layerMethods{byURL: tc.byURL})
			got, err := ladoMergeStackThrough2(f, tc.requested)
			if err != nil || len(f.stacker.merge) != 1 {
				t.Fatalf("err = %v, merge = %#v", err, f.stacker.merge)
			}
			if f.stacker.merge[0].Method != tc.want || got.Method != string(tc.want) {
				t.Fatalf("merged with %q (result %q), want %q", f.stacker.merge[0].Method, got.Method, tc.want)
			}
		})
	}
}

func TestMergeStackRefusesLayersTheLadoGateMergesDifferently(t *testing.T) {
	f := newStackFixture(2)
	f.svc.SetMergeGate(&layerMethods{byURL: map[string]ports.SCMMergeMethod{
		stackLayer1URL: ports.SCMMergeMerge, stackLayer2URL: ports.SCMMergeSquash,
	}})
	if _, err := ladoMergeStackThrough2(f, ""); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("err = %v, want ErrInvalidAction", err)
	}
	if len(f.stacker.merge) != 0 {
		t.Fatalf("merged %#v with mixed methods", f.stacker.merge)
	}
}
