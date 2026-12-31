import { getDisplayStatusLabel } from "@aoagents/product-ui";
import { describe, expect, it } from "vitest";
import { createFullAppI18n } from "../../i18n/all-messages";
import { APP_LOCALES } from "../../../shared/ui-locale";
import { ladoMergeHold } from "./lado-merge-hold";

describe("ladoMergeHold", () => {
	const ko = createFullAppI18n("ko").t;

	it("names a held run's state and reason, and nothing for a run that can merge", () => {
		expect(ladoMergeHold({ ready: false, state: "validating", reason: "base_overlap" }, ko)).toEqual({ label: "검증 중", detail: "base 이동", text: "검증 중 · base 이동" });
		expect(ladoMergeHold({ ready: true, state: "integration_pending" }, ko)).toBeUndefined();
		expect(ladoMergeHold(undefined, ko)).toBeUndefined();
	});

	it("names the earlier task a run waits behind, and says so without its issue", () => {
		const named = ladoMergeHold({ ready: false, state: "integration_pending", reason: "earlier_overlap", earlier: { issue: 41, prNumber: 42 } }, ko);
		expect(named).toEqual({
			label: "통합 대기",
			detail: "앞선 작업 #41 과 같은 파일을 바꿈 · 그 작업 뒤에 병합",
			text: "통합 대기 · 앞선 작업 #41 과 같은 파일을 바꿈 · 그 작업 뒤에 병합",
		});
		for (const earlier of [undefined, { prNumber: 42 }]) {
			expect(ladoMergeHold({ ready: false, state: "integrating", reason: "earlier_overlap", earlier }, ko)!.detail).toBe("앞선 작업과 같은 파일을 바꿈 · 그 작업 뒤에 병합");
		}
	});

	it("has words for the verdict's own reasons in every language", () => {
		for (const locale of APP_LOCALES) {
			const t = createFullAppI18n(locale).t;
			for (const reason of ["db_change_pending", "merge_state_unreadable", "earlier_overlap"]) {
				const detail = ladoMergeHold({ ready: false, state: "integrating", reason }, t)!.detail;
				expect(detail).not.toBe(reason);
				expect(detail).not.toContain("lado.reason");
			}
			const behind = ladoMergeHold({ ready: false, state: "integrating", reason: "earlier_overlap", earlier: { issue: 41 } }, t)!.detail;
			expect(behind).toContain("#41");
			expect(behind).not.toContain("lado.reason");
		}
	});

	it("shows the Merge on hold display status in the reader's language", () => {
		expect(getDisplayStatusLabel("Merge on hold", (key, values) => ko(key as never, values))).toBe("병합 보류");
	});
});
