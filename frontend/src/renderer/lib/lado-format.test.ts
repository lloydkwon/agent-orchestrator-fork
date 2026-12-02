import { describe, expect, it } from "vitest";
import { formatCompactNumber, formatResetTime } from "./lado-format";

describe("lado-format", () => {
	it("shows a reset time today as the clock time and another day with its date", () => {
		const now = new Date();
		const today = new Date(now.getFullYear(), now.getMonth(), now.getDate(), 13, 5);
		const later = new Date(today.getTime() + 3 * 24 * 60 * 60 * 1000);
		const todayText = formatResetTime(today.toISOString(), "en-US");
		const laterText = formatResetTime(later.toISOString(), "en-US");
		expect(todayText?.visible).toBe(new Intl.DateTimeFormat("en-US", { hour: "2-digit", minute: "2-digit" }).format(today));
		expect(laterText?.visible).toBe(
			new Intl.DateTimeFormat("en-US", { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" }).format(later),
		);
		expect(laterText?.full).toBe(new Intl.DateTimeFormat("en-US", { dateStyle: "full", timeStyle: "long" }).format(later));
	});

	it("has no reset time for a missing or unreadable value", () => {
		expect(formatResetTime(undefined, "en-US")).toBeNull();
		expect(formatResetTime("", "en-US")).toBeNull();
		expect(formatResetTime("not a date", "en-US")).toBeNull();
	});

	it("writes counts compactly", () => {
		expect(formatCompactNumber(1234, "en-US")).toBe("1.2K");
		expect(formatCompactNumber(12, "en-US")).toBe("12");
	});
});
