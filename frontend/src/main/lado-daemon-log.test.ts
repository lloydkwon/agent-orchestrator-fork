// @vitest-environment node
import {
	closeSync,
	existsSync,
	ftruncateSync,
	mkdirSync,
	mkdtempSync,
	openSync,
	readFileSync,
	rmSync,
	statSync,
	writeFileSync,
	writeSync,
} from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
	LADO_DAEMON_LOG_MAX_BYTES,
	LADO_STDERR_LOG_ENV,
	ladoCapDaemonLog,
	ladoPersistentDaemonEnv,
} from "./lado-daemon-log";

const dirs: string[] = [];
afterEach(() => {
	for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

function logPath(): string {
	const dir = mkdtempSync(path.join(tmpdir(), "lado-daemon-log-"));
	dirs.push(dir);
	return path.join(dir, "daemon.log");
}

function bytes(length: number): Buffer {
	const out = Buffer.alloc(length);
	for (let i = 0; i < length; i++) out[i] = i % 251;
	return out;
}

describe("ladoCapDaemonLog", () => {
	it("moves the last maxBytes of an oversized log to .1 and empties it", () => {
		const file = logPath();
		const content = bytes(100);
		writeFileSync(file, content);
		writeFileSync(`${file}.1`, "older rotation");

		expect(ladoCapDaemonLog(file, { maxBytes: 32, chunkBytes: 7 })).toBe("rotated");

		expect(statSync(file).size).toBe(0);
		expect(readFileSync(`${file}.1`)).toEqual(content.subarray(100 - 32));
	});

	it("caps at the real 16MiB limit by default", () => {
		const file = logPath();
		const content = bytes(LADO_DAEMON_LOG_MAX_BYTES + 4096);
		writeFileSync(file, content);

		expect(ladoCapDaemonLog(file)).toBe("rotated");

		expect(statSync(file).size).toBe(0);
		const rotated = readFileSync(`${file}.1`);
		expect(rotated.length).toBe(LADO_DAEMON_LOG_MAX_BYTES);
		expect(rotated.equals(content.subarray(4096))).toBe(true);
	});

	it("keeps only the last 16MiB of a log that already holds 1 GiB", () => {
		const file = logPath();
		const size = 1024 ** 3;
		const tail = bytes(LADO_DAEMON_LOG_MAX_BYTES);
		const fd = openSync(file, "w");
		try {
			ftruncateSync(fd, size);
			writeSync(fd, tail, 0, tail.length, size - tail.length);
		} finally {
			closeSync(fd);
		}
		writeFileSync(`${file}.1`, "older rotation");

		expect(ladoCapDaemonLog(file)).toBe("rotated");

		expect(statSync(file).size).toBe(0);
		const rotated = readFileSync(`${file}.1`);
		expect(rotated.length).toBe(LADO_DAEMON_LOG_MAX_BYTES);
		expect(rotated.equals(tail)).toBe(true);
	});

	it("leaves a log at or under the cap and its .1 alone", () => {
		for (const size of [32, 31, 0]) {
			const file = logPath();
			const content = bytes(size);
			writeFileSync(file, content);
			writeFileSync(`${file}.1`, "older rotation");

			expect(ladoCapDaemonLog(file, { maxBytes: 32 })).toBe("kept");

			expect(readFileSync(file)).toEqual(content);
			expect(readFileSync(`${file}.1`, "utf8")).toBe("older rotation");
		}
	});

	it("does nothing when the log does not exist or is not a file", () => {
		const file = logPath();
		expect(ladoCapDaemonLog(file, { maxBytes: 32 })).toBe("kept");
		expect(existsSync(file)).toBe(false);
		expect(existsSync(`${file}.1`)).toBe(false);

		mkdirSync(file);
		expect(ladoCapDaemonLog(file, { maxBytes: 32 })).toBe("kept");
	});

	it("warns and keeps the log when .1 cannot be written", () => {
		const file = logPath();
		const content = bytes(100);
		writeFileSync(file, content);
		mkdirSync(`${file}.1`);
		const warn = vi.fn();

		expect(ladoCapDaemonLog(file, { maxBytes: 32, warn })).toBe("failed");

		expect(readFileSync(file)).toEqual(content);
		expect(warn).toHaveBeenCalledOnce();
	});
});

describe("ladoPersistentDaemonEnv", () => {
	it("adds the crash mode without changing the given environment", () => {
		const env = { AO_OWNER: "persistent" };
		expect(ladoPersistentDaemonEnv(env)).toEqual({ AO_OWNER: "persistent", [LADO_STDERR_LOG_ENV]: "crash" });
		expect(env).toEqual({ AO_OWNER: "persistent" });
	});
});
