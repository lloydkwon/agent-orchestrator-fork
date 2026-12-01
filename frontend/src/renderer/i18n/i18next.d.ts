import "i18next";
import en from "./en.json";

// 번역 리소스 타입은 `typeof en` 이 아니라 같은 키 집합의 `Record` 로 둔다(#58).
// 같은 코드에서 `tsc --noEmit` 의 Check time 이 `typeof en` 은 608초,
// `Record<keyof typeof en, string>` 은 56초였다(TypeScript 5.9.3). 차이가 어디서
// 오는지는 측정으로 밝히지 못했다.
// JSON 을 가져온 타입의 문자열 값은 리터럴이 아니라 `string` 이라, `typeof en` 일
// 때도 t() 의 보간({{…}}) 인자를 값 문자열에 맞춰 검사하지 않았다. 되돌려도 얻는
// 검사는 없다.
// 값 타입이 바뀌는 키는 배열인 `newTask.taskPlaceholders` 하나다(`string[]` →
// `string`). 쓰는 곳(TaskComposer)은 `as never` 로 키 타입을 피해 간다.
// 키 검사가 꺼지지 않았는지는 i18next-keys.test.ts 의 @ts-expect-error 가 지킨다.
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
