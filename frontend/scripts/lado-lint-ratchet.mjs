#!/usr/bin/env node
// LADO fork (#114, docs/LJY-PRD/upstream-sync.ko.md §3): the lint ratchet for a fork that merges upstream releases.
// A sync PR brings the release's own findings, and those are new only against the fork's main. So when the ratchet
// fails against its usual base, it runs once more against the upstream release the fork last merged: a tree with no
// finding beyond that release's passes. Raise UPSTREAM_RELEASE to the merged tag's commit at every sync.
import { spawnSync } from "node:child_process";
import path from "node:path";
import { fileURLToPath } from "node:url";

const UPSTREAM_RELEASE = "efc71b570b2dac30db5f6f4acea2c6c8e7388987"; // v0.16.3

const scripts = path.dirname(fileURLToPath(import.meta.url));
const ratchet = (env) =>
	spawnSync(process.execPath, [path.join(scripts, "lint-ratchet.mjs"), ...process.argv.slice(2)], { encoding: "utf8", env });
const show = (run) => {
	process.stdout.write(run.stdout ?? "");
	process.stderr.write(run.stderr ?? "");
};

const usual = ratchet(process.env);
if (usual.status !== 1) {
	show(usual);
	process.exit(usual.status ?? 1);
}

const git = (stderr, ...args) => spawnSync("git", args, { cwd: scripts, stdio: ["ignore", "ignore", stderr] }).status === 0;
if (!git("ignore", "cat-file", "-e", `${UPSTREAM_RELEASE}^{commit}`)) git("inherit", "fetch", "--depth=1", "origin", UPSTREAM_RELEASE);

const sinceRelease = ratchet({ ...process.env, AO_LINT_BASE: UPSTREAM_RELEASE });
if (sinceRelease.status !== 0) show(usual);
show(sinceRelease);
if (sinceRelease.status === 0) console.log("The findings its usual base does not have came with that upstream release.");
process.exit(sinceRelease.status ?? 1);
