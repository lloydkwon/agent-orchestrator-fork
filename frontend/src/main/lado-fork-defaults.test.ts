// @vitest-environment node
// LADO fork defaults (docs/LJY-PRD/TDD.md §10-§11). These pin the values an
// upstream merge must not quietly restore: where the app updates from, where it
// sends telemetry, and whether it keeps the daemon after the app quits.
import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";
import { DEFAULT_POSTHOG_PROJECT_KEY } from "../shared/posthog-config";
import {
	DEFAULT_DAEMON_SENTRY_DSN,
	DEFAULT_ELECTRON_SENTRY_DSN,
	NIGHTLY_DAEMON_SENTRY_DSN,
	NIGHTLY_ELECTRON_SENTRY_DSN,
} from "../shared/sentry-config";
import { keepDaemonAlive } from "./daemon-owner";
import { MAC_V2_REPOSITORY } from "./mac-differential-v2-protocol";
import { desktopPostHogEnabled } from "./posthog-policy";

const FORK_REPO = "LJY981008/agent-orchestrator-fork";

describe("keepDaemonAlive with the packaged LADO default", () => {
	it("keeps the daemon when AO_KEEP_DAEMON is unset or blank", () => {
		expect(keepDaemonAlive({}, true)).toBe(true);
		expect(keepDaemonAlive({ AO_KEEP_DAEMON: "" }, true)).toBe(true);
		expect(keepDaemonAlive({ AO_KEEP_DAEMON: "   " }, true)).toBe(true);
	});

	it.each(["1", "true", "YES", "on"])("keeps the daemon for truthy value %j", (value) => {
		expect(keepDaemonAlive({ AO_KEEP_DAEMON: value }, true)).toBe(true);
	});

	// Any explicit value outside the truthy allowlist turns the default off, so
	// "off", "no" and typos such as "disable" never keep the daemon by surprise.
	it.each(["0", "false", "off", "No", "disable", "random"])("lets explicit value %j turn it off", (value) => {
		expect(keepDaemonAlive({ AO_KEEP_DAEMON: value }, true)).toBe(false);
	});

	// #114: upstream v0.16.3 has the exit handler read the choice made when the
	// daemon was spawned, so the fork default lives where that choice is made.
	it("asks the Background setting wherever the app decides to keep the daemon", () => {
		const main = readFileSync(path.join(SRC, "main.ts"), "utf8");
		const decisions = main.match(/keepDaemonAlive\(process\.env[^\n]*/g) ?? [];
		expect(decisions).toHaveLength(3);
		for (const decision of decisions) {
			expect(decision).toContain("keepDaemonAlive(process.env, ladoDesktop.keepDaemonDefault())");
		}
		expect(main).toContain("daemonProcessKeepAlive = keep;");
		expect(main).toContain("if (daemonProcess && !daemonProcessKeepAlive && ");
	});
});

describe("telemetry defaults", () => {
	it("ships no PostHog project key and no Sentry DSN", () => {
		expect(DEFAULT_POSTHOG_PROJECT_KEY).toBe("");
		// #63: upstream split the DSN into the daemon's and the desktop's projects.
		expect(DEFAULT_DAEMON_SENTRY_DSN).toBe("");
		expect(DEFAULT_ELECTRON_SENTRY_DSN).toBe("");
		expect(NIGHTLY_DAEMON_SENTRY_DSN).toBe("");
		expect(NIGHTLY_ELECTRON_SENTRY_DSN).toBe("");
	});

	// Without a key the app sends nothing, so the hashed machine id (upstream
	// 9852) is never read either: attachMachineIdHash runs behind this gate.
	it("keeps product analytics off in a packaged build, even when asked for", () => {
		expect(desktopPostHogEnabled({}, true, DEFAULT_POSTHOG_PROJECT_KEY, () => false)).toBe(false);
		expect(desktopPostHogEnabled({ AO_TELEMETRY_REMOTE: "posthog" }, true, DEFAULT_POSTHOG_PROJECT_KEY, () => false)).toBe(false);
	});

	it("starts the daemon with remote telemetry off and never records or autocaptures", () => {
		const main = readFileSync(path.join(SRC, "main.ts"), "utf8");
		expect(main).toContain('AO_TELEMETRY_REMOTE: process.env.AO_TELEMETRY_REMOTE ?? "off"');
		const renderer = readFileSync(path.join(SRC, "renderer/lib/telemetry.ts"), "utf8");
		expect(renderer).toMatch(/\n\t+autocapture: false,/);
		expect(renderer).toMatch(/\n\t+disable_session_recording: true,/);
		// Session replay needs VITE_AO_OFFICIAL_BUILD, which only upstream's release workflow sets.
		expect(renderer).toContain('bindSessionReplay(posthog, import.meta.env.VITE_AO_OFFICIAL_BUILD === "true"');
	});
});

const SRC = path.resolve(__dirname, "..");

// Addresses a build downloads itself from and keys it reports to. A link to a
// page of upstream's repository is not one. src/docs is the documentation site.
const UPSTREAM_ENDPOINT =
	/OrchestratorInc\/agent-orchestrator\/(?:releases|main\/scripts|main\/desktop)|repos\/OrchestratorInc\/agent-orchestrator|phc_[A-Za-z0-9]{8}|ingest\.us\.sentry\.io/;

describe("upstream addresses", () => {
	it("names no upstream update source, analytics key or Sentry DSN in product code", () => {
		const files = readdirSync(SRC, { recursive: true, encoding: "utf8" }).filter(
			(file) => /\.(ts|tsx|json|html)$/.test(file) && !/\.test\.tsx?$/.test(file) && !file.startsWith(`docs${path.sep}`),
		);
		expect(files.length).toBeGreaterThan(500);
		const found = files.filter((file) => UPSTREAM_ENDPOINT.test(readFileSync(path.join(SRC, file), "utf8")));
		expect(found).toEqual([]);
	});

	it("packages the fork's release source and home page", () => {
		const forge = readFileSync(path.resolve(SRC, "../forge.config.ts"), "utf8");
		expect(forge).toContain(`const DEFAULT_RELEASE_REPO = "${FORK_REPO}";`);
		expect(forge).not.toContain("github.com/OrchestratorInc/");
	});
});

describe("update sources", () => {
	afterEach(() => {
		vi.restoreAllMocks();
		vi.unstubAllGlobals();
		vi.doUnmock("electron");
		vi.resetModules();
	});

	it("accepts macOS differential update metadata only from the fork", () => {
		expect(MAC_V2_REPOSITORY).toBe(FORK_REPO);
	});

	it("reads the desktop version floor from the fork and falls back to the fork's releases page", async () => {
		const openExternal = vi.fn(() => Promise.resolve());
		vi.doMock("electron", () => ({
			app: { isPackaged: true, getVersion: () => "0.1.0", quit: vi.fn() },
			dialog: { showMessageBox: vi.fn(() => Promise.resolve({ response: 0 })) },
			shell: { openExternal },
		}));
		const fetchMock = vi.fn(
			async () => ({ ok: true, status: 200, json: async () => ({ min: "0.2.0" }) }) as unknown as Response,
		);
		vi.stubGlobal("fetch", fetchMock);

		const { checkDesktopVersionFloor } = await import("./desktop-version-floor");
		await checkDesktopVersionFloor();

		expect(fetchMock).toHaveBeenCalledWith(
			`https://raw.githubusercontent.com/${FORK_REPO}/main/desktop-version-floor.json`,
			expect.anything(),
		);
		expect(openExternal).toHaveBeenCalledWith(`https://github.com/${FORK_REPO}/releases/latest`);
	});

	it("lists feature builds from the fork when no bundled app-update.yml names a repo", async () => {
		vi.doMock("electron", () => ({ app: { isPackaged: false, getVersion: () => "0.2.0" } }));
		const fetchMock = vi.fn(async () => ({ ok: true, status: 200, json: async () => [] }) as unknown as Response);
		vi.stubGlobal("fetch", fetchMock);

		const { listFeatureBuilds } = await import("./feature-builds");
		await listFeatureBuilds();

		expect(fetchMock).toHaveBeenCalledWith(
			`https://api.github.com/repos/${FORK_REPO}/releases?per_page=100`,
			expect.anything(),
		);
	});
});
