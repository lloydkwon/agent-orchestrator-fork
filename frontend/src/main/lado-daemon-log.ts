// LADO fork (#116, LJY 224): the persistent daemon's stderr is appended to
// ~/.ao/daemon.log, which had no cap and grew to gigabytes. Before each
// persistent launch the app moves the file's last 16MiB to daemon.log.1 and
// empties it, and tells the daemon to keep its logger's lines off stderr once
// its own capped log is open, so this file holds early startup lines, the few
// lines logged through the default slog logger, and panics.
import { closeSync, openSync, readSync, statSync, truncateSync, writeSync } from "node:fs";

export const LADO_DAEMON_LOG_MAX_BYTES = 16 * 1024 * 1024;
export const LADO_STDERR_LOG_ENV = "AO_LADO_STDERR_LOG";
const COPY_CHUNK_BYTES = 1024 * 1024;

export type LadoDaemonLogCap = "kept" | "rotated" | "failed";

export interface LadoDaemonLogCapOptions {
	maxBytes?: number;
	chunkBytes?: number;
	warn?: (message: string) => void;
}

// ladoCapDaemonLog keeps logPath within maxBytes. A larger file has its last
// maxBytes written to `${logPath}.1` and is then emptied; the copy is read in
// chunks, never more than maxBytes at once. A missing file or one at or under
// the cap is left alone. It never throws: the daemon starts either way.
export function ladoCapDaemonLog(logPath: string, options: LadoDaemonLogCapOptions = {}): LadoDaemonLogCap {
	const maxBytes = options.maxBytes ?? LADO_DAEMON_LOG_MAX_BYTES;
	const chunkBytes = Math.max(1, Math.min(options.chunkBytes ?? COPY_CHUNK_BYTES, maxBytes));
	let size: number;
	try {
		const info = statSync(logPath);
		if (!info.isFile()) return "kept";
		size = info.size;
	} catch {
		return "kept";
	}
	if (size <= maxBytes) return "kept";
	let source: number | undefined;
	let target: number | undefined;
	try {
		source = openSync(logPath, "r");
		target = openSync(`${logPath}.1`, "w");
		const buffer = Buffer.alloc(chunkBytes);
		let position = size - maxBytes;
		while (position < size) {
			const read = readSync(source, buffer, 0, Math.min(chunkBytes, size - position), position);
			if (read <= 0) break;
			let written = 0;
			while (written < read) written += writeSync(target, buffer, written, read - written);
			position += read;
		}
		closeSync(target);
		target = undefined;
		truncateSync(logPath, 0);
		return "rotated";
	} catch (err) {
		options.warn?.(`AO: could not cap ${logPath}; starting the daemon with it as is: ${String(err)}`);
		return "failed";
	} finally {
		for (const fd of [target, source]) {
			if (fd === undefined) continue;
			try {
				closeSync(fd);
			} catch {
				// best-effort
			}
		}
	}
}

// ladoPersistentDaemonEnv adds the variable that keeps a persistent daemon's
// slog lines off its stderr (the daemon removes it from its own environment).
export function ladoPersistentDaemonEnv(env: NodeJS.ProcessEnv): NodeJS.ProcessEnv {
	return { ...env, [LADO_STDERR_LOG_ENV]: "crash" };
}
