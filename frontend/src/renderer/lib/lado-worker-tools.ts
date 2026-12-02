// LADO fork: the LADO worker tools setting (issue #67). While trimming is on,
// the Claude Code workers LADO starts get only AO's ao server and the MCP
// servers in this list, and none of the claude.ai connectors, plugin MCP
// servers or unused built-in tools. A change applies to the next worker start.
import type { components } from "../../api/schema";
import { apiClient } from "./api-client";
import { aoBridge } from "./bridge";
import { LadoApiError, ladoError } from "./lado";

export type LadoWorkerToolsSettings = components["schemas"]["LadoWorkerToolsSettingsResponse"];

/** The only definition of the LADO worker tools query key. */
export const ladoWorkerToolsQueryKey = ["lado", "worker-tools", "settings"] as const;

// The daemon's rule for one MCP server name (domain.LadoWorkerToolsSettings.Validate).
const serverNamePattern = /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/;
// AO's own MCP server, always attached and never in the list.
const reservedServerName = "ao";

/** Why a name cannot join the list, checked before anything is sent; null when it can. */
export type LadoWorkerToolsNameProblem = "invalidName" | "duplicate";

export function ladoWorkerToolsNameProblem(name: string, servers: readonly string[]): LadoWorkerToolsNameProblem | null {
	if (!serverNamePattern.test(name) || name.toLowerCase() === reservedServerName) return "invalidName";
	const folded = name.toLowerCase();
	if (servers.some((server) => server.toLowerCase() === folded)) return "duplicate";
	return null;
}

export async function fetchLadoWorkerTools(): Promise<LadoWorkerToolsSettings> {
	const { data, error } = await apiClient.GET("/api/v1/lado/worker-tools");
	if (error) throw ladoError(error, "Could not read the LADO worker tools setting");
	return data;
}

/**
 * Whether next turns trimming off or lists a name current does not, with the
 * daemon's rule (domain.LadoWorkerToolsSettings.Widens): names compare exactly.
 */
export function ladoWorkerToolsWidens(current: LadoWorkerToolsSettings, next: LadoWorkerToolsSettings): boolean {
	const adds = next.mcpServers.some((name) => !current.mcpServers.includes(name));
	return adds || (current.trim && !next.trim);
}

/**
 * Replaces the LADO worker tools setting. Narrowing it is a plain call.
 * Widening it lets unattended workers use more tools on their own, so in the
 * desktop app the main process asks the developer to confirm and signs the
 * change; null means the developer cancelled and nothing changed. In a browser
 * the call goes to the daemon directly, which accepts widening only in
 * development (AO_LADO_DEV_PRESENCE=1).
 */
export async function updateLadoWorkerTools(
	current: LadoWorkerToolsSettings,
	next: LadoWorkerToolsSettings,
): Promise<LadoWorkerToolsSettings | null> {
	const body = { trim: next.trim, mcpServers: [...next.mcpServers] };
	if (ladoWorkerToolsWidens(current, next)) {
		// The bridge answers null when there is no desktop main process to ask.
		const result = (await aoBridge.lado?.presence?.changeWorkerTools?.(body)) ?? null;
		if (result) {
			if (result.status === "cancelled") return null;
			if (result.status === "error") throw new LadoApiError(result.message, result.code, result.details);
			return result.settings;
		}
	}
	const { data, error } = await apiClient.PUT("/api/v1/lado/worker-tools", { body });
	if (error) throw ladoError(error, "Could not change the LADO worker tools setting");
	return data;
}
