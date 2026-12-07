// Separate Sentry projects identify errors from the Go daemon and the desktop
// Electron surfaces. The daemon sends only when its existing consent gate allows
// it. Electron main sends consented desktop errors; renderer captures pass
// through the existing main-owned policy boundary. Mobile has its own project and DSN
// in packages/mobile because the Expo bundle cannot reach frontend/src.
// These client DSNs are write-only ingest endpoints, not secrets.
//
// LADO fork: no DSN ships with the fork, so crash reports never reach the
// upstream projects even from a build that sets AO_PUBLISHED_BUILD=1
// (docs/LJY-PRD/TDD.md §11). A blank DSN leaves Sentry a no-op;
// AO_SENTRY_DSN and AO_ELECTRON_SENTRY_DSN still opt in with your own project.
export const DEFAULT_DAEMON_SENTRY_DSN = "";

export const DEFAULT_ELECTRON_SENTRY_DSN = "";

// Nightly builds send every non-fatal error (no 1-in-10 install sample) through
// these keys instead. Each has a low daily rate limit in Sentry, so events over
// it are dropped at ingestion without spending the org quota.
export const NIGHTLY_DAEMON_SENTRY_DSN =
	"https://b6002173da1c022079ef394cd454cbc3@o4511955966361600.ingest.us.sentry.io/4512334276329472";

export const NIGHTLY_ELECTRON_SENTRY_DSN =
	"https://574e4eb0292a05a96d588c31f0f7102e@o4511955966361600.ingest.us.sentry.io/4512334283931648";

// Only a published stable (0.14.10), release candidate (0.15.8-rc.1) or nightly
// (0.14.11-nightly.202611100625) build reports errors. A release candidate
// reports as stable (sentryEnvironment) and differs only by its version. A self-built copy can carry any version (0.13.0,
// 0.14.10+fork.1), so the release build also bakes AO_PUBLISHED_BUILD=1 into
// Electron main (vite.main.config.ts, set by build-artifacts.yml).
const PUBLISHED_VERSION = /^\d+\.\d+\.\d+(?:-nightly\.\d{12}|-rc\.\d+)?$/;

export function isPublishedSentryBuild(version: string, isDev: boolean): boolean {
	return !isDev && process.env.AO_PUBLISHED_BUILD === "1" && PUBLISHED_VERSION.test(version.trim());
}

export function daemonSentryDsn(override: string | undefined, version: string, isDev: boolean): string {
	if (override !== undefined) return override;
	if (!isPublishedSentryBuild(version, isDev)) return "";
	return sentryEnvironment(version) === "nightly" ? NIGHTLY_DAEMON_SENTRY_DSN : DEFAULT_DAEMON_SENTRY_DSN;
}

export const SAFE_FUNCTION = /^[A-Za-z_$][A-Za-z0-9_$.:<>]*$/;
export const SAFE_APP_ASSET = /^assets\/[A-Za-z0-9_][A-Za-z0-9_.-]{0,80}-[A-Za-z0-9_-]{8,16}\.(?:js|mjs)$/;

// Stack text is writable by JavaScript. Only fixed names can cross the sender.
const SAFE_FUNCTION_NAMES = new Set([
	"ChatWorkspace", "ChatWorkspaceContent", "SessionView", "LazyChunkBoundary",
	"TelemetryBoundary", "bindRendererErrorHandlers", "captureRendererException",
	"initMainSentry", "startDaemon", "startDaemonInner", "startDaemonForRestart",
]);

export function safeSentryFunctionName(value: unknown, fallback: string): string {
	return typeof value === "string" && SAFE_FUNCTION_NAMES.has(value) ? value : fallback;
}

export { safeSentryExceptionType } from "../../../packages/shared/telemetry/sentry-message";

// Keep this version mapping aligned with sentryEnvironment in the Go daemon.
export function sentryEnvironment(version: string): "unknown" | "nightly" | "development" | "stable" {
	const value = version.trim().toLowerCase();
	if (!value) return "unknown";
	if (value.includes("nightly")) return "nightly";
	if (value.includes("edge") || value.includes("pr")) return "development";
	return "stable";
}
