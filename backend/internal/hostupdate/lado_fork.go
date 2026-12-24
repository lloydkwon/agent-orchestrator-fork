package hostupdate

// installerURL is blank in the LADO fork (v0.16.2 sync, decision 8). Upstream names
// the self-hosted installer of its own main branch, which would replace the
// fork's build on this host.
var installerURL = ""

// serviceUpdatesFromFork reports whether a service host may update itself. The
// fork publishes no host package, so it never may: such a host reports the
// update as unsupported. A desktop app host updates from the app's own
// release source, which is the fork's (forge.config.ts).
func serviceUpdatesFromFork() bool { return installerURL != "" }
