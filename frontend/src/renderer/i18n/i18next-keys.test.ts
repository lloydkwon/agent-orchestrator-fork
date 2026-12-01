import { describe, expect, it } from "vitest";
import { createAppI18n } from "./instance";

// i18next.d.ts 의 CustomTypeOptions.resources 가 t() 의 키 이름을 en.json 의 키로
// 묶는지 지킨다(#58). 이 파일은 타입 검사(npm run typecheck)에 들어간다.
// 선언이 빠지거나 키를 string 으로 풀면, 아래 @ts-expect-error 가 쓰이지 않아
// 타입 검사가 «Unused '@ts-expect-error' directive»(TS2578)로 실패한다.
describe("i18next 번역 키 타입", () => {
	it("en.json 에 있는 키를 받고, 복수형 키는 접미사 없이 받는다", () => {
		const i18n = createAppI18n("en");

		expect(i18n.t("browser.annotationCount", { count: 1 })).toBe("1 annotation");
		expect(i18n.t("browser.annotationCount", { count: 2 })).toBe("2 annotations");
	});

	it("en.json 에 없는 키는 타입 검사에서 막는다", () => {
		const i18n = createAppI18n("en");
		const missingKey = "i18n.typecheck.keyThatDoesNotExist";

		// @ts-expect-error 없는 키다. 이 줄이 오류가 아니게 되면 키 검사가 꺼진 것이다.
		const translated = i18n.t("i18n.typecheck.keyThatDoesNotExist");

		// 실행 때는 i18next 가 찾지 못한 키를 그대로 돌려준다.
		expect(translated).toBe(missingKey);
	});
});
