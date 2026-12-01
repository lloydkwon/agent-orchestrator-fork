import "i18next";
import en from "./en.json";

// 번역 리소스 타입에는 키 이름만 넣는다(#58). 값까지 `typeof en` 으로 넣으면
// i18next 타입이 t() 호출마다 값 문자열의 보간({{…}})·복수형을 계산해,
// 타입 검사가 10분 넘게 걸렸다(CI 17~26분). 그래서 t() 의 보간 인자는 값
// 문자열에 맞춰 검사하지 않고, 키 이름만 검사한다. 키 검사가 꺼지지 않았는지는
// i18next-keys.test.ts 의 @ts-expect-error 가 지킨다.
declare module "i18next" {
	interface CustomTypeOptions {
		defaultNS: "translation";
		returnNull: false;
		keySeparator: false;
		resources: {
			translation: Record<keyof typeof en, string>;
		};
	}
}
