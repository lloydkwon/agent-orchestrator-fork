package domain

import "testing"

func TestLadoSameRemoteHost(t *testing.T) {
	for _, tc := range []struct {
		remote, host string
		want         bool
	}{
		{"ssh://git@gitlab.example.com:30022/a/b/c.git", "gitlab.example.com", true},
		{"ssh://git@GitLab.example.com:30022/a/b.git", "gitlab.example.com:8443", true},
		{"git@gitlab.example.com:a/b.git", "gitlab.example.com:8443", true},
		{"https://gitlab.example.com:8443/a/b.git", "gitlab.example.com:8443", true},
		{"https://gitlab.example.com:8443/a/b.git", "gitlab.example.com", false},
		{"ssh://git@other.example.com:30022/a/b.git", "gitlab.example.com", false},
		{"ssh://git@gitlab.example.com:30022/a/b.git", "", false},
		{"not a url", "gitlab.example.com", false},
	} {
		if got := LadoSameRemoteHost(tc.remote, tc.host); got != tc.want {
			t.Errorf("LadoSameRemoteHost(%q, %q) = %v, want %v", tc.remote, tc.host, got, tc.want)
		}
	}
}
