package domain_test

// LADO fork (#62): tests of the upstream sync record.

import (
	"reflect"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

func TestLadoUpstreamReleaseTag(t *testing.T) {
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"v0.15.8", true},
		{"v0.0.0", true},
		{"v10.200.3000", true},
		{"v0.16.0-rc.1", false},
		{"v0.16.0-nightly.20261201", false},
		{"nightly-20261201", false},
		{"0.15.8", false},
		{"v01.2.3", false},
		{"v1.02.3", false},
		{"v1.2.03", false},
		{"v1.2", false},
		{"v1.2.3.4", false},
		{"V1.2.3", false},
		{"v1.2.3 ", false},
		{" v1.2.3", false},
		{"refs/tags/v1.2.3", false},
		{"v1.2.3^{}", false},
		{"", false},
	} {
		if got := domain.LadoUpstreamReleaseTag(tc.name); got != tc.want {
			t.Errorf("LadoUpstreamReleaseTag(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestLadoUpstreamLatestTag(t *testing.T) {
	for _, tc := range []struct {
		names  []string
		want   string
		wantOK bool
	}{
		{[]string{"v0.9.0", "v0.10.0"}, "v0.10.0", true},
		{[]string{"v0.10.0", "v0.9.0"}, "v0.10.0", true},
		{[]string{"v1.2.3-rc.1", "v1.2.3"}, "v1.2.3", true},
		{[]string{"v1.2.3", "v1.2.3-rc.1", "v1.2.2"}, "v1.2.3", true},
		{[]string{"v1.9.9", "v2.0.0", "v1.10.0"}, "v2.0.0", true},
		{[]string{"v0.15.9", "v0.15.10"}, "v0.15.10", true},
		// Numbers past any integer type still compare.
		{[]string{"v0.99999999999999999999.0", "v0.100000000000000000000.0"}, "v0.100000000000000000000.0", true},
		{[]string{"v1.2.3"}, "v1.2.3", true},
		{[]string{"v1.3.0-rc.1", "nightly-20261201"}, "", false},
		{nil, "", false},
	} {
		got, ok := domain.LadoUpstreamLatestTag(tc.names)
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("LadoUpstreamLatestTag(%q) = %q, %v; want %q, %v", tc.names, got, ok, tc.want, tc.wantOK)
		}
	}
}

// upstreamSyncForTest is a sync of two releases, the newer one taken in
// with a merge that named its rc.
func upstreamSyncForTest() domain.LadoUpstreamSync {
	return domain.LadoUpstreamSync{
		Remote: domain.LadoUpstreamRemote,
		URL:    "https://github.com/OrchestratorInc/agent-orchestrator.git",
		Base:   strings.Repeat("0", 40),
		Merges: []domain.LadoUpstreamMerge{
			{Commit: strings.Repeat("1", 40), Tag: "v0.15.6", TagCommit: strings.Repeat("2", 40)},
			{Commit: strings.Repeat("3", 40), Tag: "v0.15.8", TagCommit: strings.Repeat("4", 40)},
		},
		OwnMerges: []string{strings.Repeat("1", 40), strings.Repeat("5", 40), strings.Repeat("3", 40)},
		Commits:   1234,
	}
}

// A record without the upstream field keeps the content and the hash it had
// before #62: integration approvals sign them.
func TestLadoUpstreamSyncKeepsOldHashes(t *testing.T) {
	const wantSHA = "13c8fd899ec18cbd14d62756d40f53903f73fa31b95f1112bb01e905b76f12d3"
	v := fixedLadoVerification(t, fixedLadoVerifyDetails())
	if got := ladoVerifySHA(t, v); got != wantSHA {
		t.Fatalf("SHA256 of the fixed record = %s, want %s", got, wantSHA)
	}
	if _, ok, err := v.UpstreamSync(); ok || err != nil {
		t.Fatalf("UpstreamSync of a record without upstream = %v, %v", ok, err)
	}
	item, err := domain.NewLadoVerifyItem(domain.LadoVerifyCommitMessages, domain.LadoVerifyInfo, "", domain.LadoCommitMessagesDetails{})
	if err != nil || string(item.Details) != `{"commits":[],"prTitle":{"text":"","result":""}}` {
		t.Fatalf("empty commit_messages details = %s (%v)", item.Details, err)
	}
	if _, ok, err := (domain.LadoVerification{}).UpstreamSync(); ok || err != nil {
		t.Fatalf("UpstreamSync of a record without items = %v, %v", ok, err)
	}
}

func TestLadoUpstreamSyncInTheRecord(t *testing.T) {
	sync := upstreamSyncForTest()
	details := fixedLadoVerifyDetails()
	messages := details[2].(domain.LadoCommitMessagesDetails)
	messages.Upstream = &sync
	details[2] = messages
	v := fixedLadoVerification(t, details)

	content, err := v.Content()
	if err != nil {
		t.Fatalf("Content: %v", err)
	}
	wantDetails := `"prTitle":{"text":"wip","result":"unclear"},"upstream":{"remote":"inc","url":"https://github.com/OrchestratorInc/agent-orchestrator.git",` +
		`"base":"0000000000000000000000000000000000000000","merges":[` +
		`{"commit":"1111111111111111111111111111111111111111","tag":"v0.15.6","tagCommit":"2222222222222222222222222222222222222222"},` +
		`{"commit":"3333333333333333333333333333333333333333","tag":"v0.15.8","tagCommit":"4444444444444444444444444444444444444444"}],` +
		`"ownMerges":["1111111111111111111111111111111111111111","5555555555555555555555555555555555555555","3333333333333333333333333333333333333333"],` +
		`"commits":1234}}}`
	if !strings.Contains(string(content), wantDetails) {
		t.Fatalf("Content =\n%s\nwant it to hold\n%s", content, wantDetails)
	}
	const oldSHA = "13c8fd899ec18cbd14d62756d40f53903f73fa31b95f1112bb01e905b76f12d3"
	withSHA := ladoVerifySHA(t, v)
	if withSHA == oldSHA {
		t.Fatal("the upstream sync left the record's hash as it was")
	}
	// What the sync says is part of what an approval signs.
	other := upstreamSyncForTest()
	other.Merges[1].Tag = "v0.15.7"
	messages.Upstream = &other
	details[2] = messages
	if ladoVerifySHA(t, fixedLadoVerification(t, details)) == withSHA {
		t.Fatal("another tag kept the record's hash")
	}

	got, ok, err := v.UpstreamSync()
	if err != nil || !ok || !reflect.DeepEqual(got, upstreamSyncForTest()) {
		t.Fatalf("UpstreamSync = %+v, %v, %v; want %+v", got, ok, err, upstreamSyncForTest())
	}
	if last := got.Last(); last != upstreamSyncForTest().Merges[1] {
		t.Fatalf("Last = %+v, want the newest merge", last)
	}
	if last := (domain.LadoUpstreamSync{}).Last(); last != (domain.LadoUpstreamMerge{}) {
		t.Fatalf("Last of a sync without merges = %+v, want the zero merge", last)
	}
}

// Nil lists of the sync encode as [], and the caller's sync stays as it was.
func TestLadoUpstreamSyncEmptyLists(t *testing.T) {
	sync := domain.LadoUpstreamSync{Remote: domain.LadoUpstreamRemote, Base: "b"}
	item, err := domain.NewLadoVerifyItem(domain.LadoVerifyCommitMessages, domain.LadoVerifyInfo, domain.LadoCodeNotRequired,
		domain.LadoCommitMessagesDetails{Upstream: &sync})
	want := `{"commits":[],"prTitle":{"text":"","result":""},"upstream":{"remote":"inc","url":"","base":"b","merges":[],"ownMerges":[],"commits":0}}`
	if err != nil || string(item.Details) != want {
		t.Fatalf("details = %s (%v), want %s", item.Details, err, want)
	}
	if sync.Merges != nil || sync.OwnMerges != nil {
		t.Fatalf("the caller's sync changed: %+v", sync)
	}
}
