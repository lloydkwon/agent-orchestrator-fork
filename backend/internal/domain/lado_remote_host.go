package domain

import "strings"

// LadoSameRemoteHost reports whether the git remote is on the web host (LADO
// fork). An ssh:// or scp-style remote names the SSH port or none, never the
// web port, so its host is compared by name alone; an http(s) remote must have
// the same host and port. False when remote is not a repository URL.
func LadoSameRemoteHost(remote, host string) bool {
	id, err := ParseRepositoryIdentity(remote)
	if err != nil || host == "" {
		return false
	}
	host = strings.ToLower(host)
	return id.Host == host || (isSSHRemote(remote) && hostWithoutPort(id.Host) == hostWithoutPort(host))
}
