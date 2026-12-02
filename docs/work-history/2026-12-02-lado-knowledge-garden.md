# 2026-12-02 지식 노트 보관·합치기와 자동 정리(정원사) (#113)

- 이슈: [#113](https://github.com/LJY981008/agent-orchestrator-fork/issues/113)
- 계획: 리비전 1, 2026-12-02 승인. 결정은 [adr/0017](../LJY-PRD/adr/0017-knowledge-archive-and-gardener.md), 설계는 [TDD §5.1](../LJY-PRD/TDD.md) 의 "Project knowledge".
- 이 포크(lloydkwon): 이슈 #94 에서 LJY 포크의 커밋 `956987216a977e0463f7ffcef63a48efb2f9a61b`(PR 117)를 `git cherry-pick -x` 로 들여왔다. 0015·0016 이 이미 쓰여 ADR 은 0017 이고, 단계별 모델(LJY #103)이 없어 정원사는 계획 워커와 같은 하네스·모델·effort(`planAgent`, 프로젝트 오케스트레이터의 것)로 뜬다. 아래 «plan 단계 모델»은 LJY 포크의 동작이다.
- 실행: LADO 가 파트 8개를 따로 워커로 돌리고(domain → store·readonly·prompts 동시 → gardenstate → api·garden → frontend) 통합 브랜치 `lado/b74831f1/dd9f29f3/integration` 에 병합했다. 통합 워커가 파트 사이 검수, 데몬 배선·교차 테스트(17단계), 문서·전체 검사·PR(18단계)을 맡았다.

## 파트별 결과

| 파트 | 단계 | 커밋 | 내용 |
| --- | --- | --- | --- |
| domain | 1–2 | `822d890cfe` | 보관 기록·이유 검사, 합치기 검사·`slug@rev`, 정원사 설정(기본값·범위)·보고서 YAML 검사, `lado:garden/` 요청 id·해시, 명령 문법(`LadoKnowledgeCommandHeads`·`Usage`·`Example`·`Matches`), 목차 우선순위와 보관 절 |
| store | 3–4 | `6061f4721a` | `Archive`·`Restore`·`OwnerRestore`·`Merge`·`Confirm`·`Archived`·`NotesCreatedByRun`, `archive.json` 8 MiB, 보관 보존(180일·1000개), `LADO_KNOWLEDGE_UNCHECKABLE` |
| readonly | 5–6 | `8c29aae7f9` | 정원사 훅 판정(`cli/lado_plan_worker_gardener.go`), 환경 표시 `AO_LADO_KNOWLEDGE_GARDENER=1`, 게이트 `Gardens`·`LADO_GARDENER_REQUIRED`·읽기 전용 |
| prompts | 7–8 | `22b8532b6a` | 역할별 지식 절(같은 영역 고치기, 설계자는 write 만), 정원사 지시문, 통합 워커의 "Project knowledge of this run" |
| gardenstate | 9–10 | `e4c1ee7459` | `.lado/garden.json`·보고서 파일, 변경 상한(`GARDEN_LIMIT`·`GARDEN_CLOSED`), 정원사 쓰기의 base ref 근거, 작업 목록, `GardenDue`·`nothing_to_do` |
| api | 11–12 | `a096fb8630` | 세션·앱 라우트 8개, GET 의 `archived`·`garden`, OpenAPI·`schema.ts`, CLI `archive`·`merge`·`restore`·`confirm`·`garden-report` |
| garden | 13–14 | `6e8d2fcd33` | `DriveKnowledgeGardens`(30분 판정, 전체 하나, 경보 없는 대기, plan 단계 모델, 실패 코드, 재시작 이어보기), `projectAgent`·`launchHold` 분리 |
| frontend | 15–16 | `1f44a80443` | 지식 카드의 보관 목록·되돌리기, 자동 정리 설정·실행·보고서·지금 정리, 8개 locale |

## 계획과 다른 점 (파트가 정한 것)

- **리비전:** 새 노트(write·merge)는 같은 slug 보관본의 가장 높은 리비전 다음에서 시작하고, 되돌리기도 그 다음 리비전이 된다. 보관본이 하나면 계획대로 "보관 리비전+1" 이다. 같은 slug 를 여러 번 보관·되살려도 리비전이 겹치지 않게 하려는 것이다.
- **이름 겹침:** 보관 파일 이름이 이미 있으면(손으로 넣은 파일 등) `LADO_KNOWLEDGE_EXISTS` + `details.archived` 로 거절한다.
- **되돌리기 대상 없음:** 보관에 없는 리비전의 되돌리기는 404 가 아니라 `LADO_KNOWLEDGE_CHANGED`(최신 보관 리비전)다.

## 통합 검수

파트들을 서로, 그리고 계획 전체와 맞춰 봤다. 메서드 이름(gardenstate 의 고정 이름을 게이트·루프·컨트롤러가 그대로 씀), 오류 코드, 클라이언트 요청 id(`lado:garden/<project>/<run>/<attempt>`, 해시), CLI·컨트롤러 DTO, 대기 이유·실패 코드(루프 상수 ↔ 화면 i18n 키)는 맞았다. `*ladoknowledge.Service` 가 `ladotask.Gardens`·`ladoqueue.Knowledge`·`ladogate.Gardens` 를 모두 만족하는 것도 확인했다. 고친 것:

1. **명령 문법이 cli 에 두 번 있었다**(readonly ↔ domain). 계획은 문법을 domain 에 한 번만 두기로 했는데, 계획 워커 훅의 `ladoKnowledgeWriteHead` 정규식이 domain 의 write 머리와 같은 내용으로 따로 남아 있었고, 정원사 훅은 domain 의 `LadoKnowledgeCommandMatches` 와 같은 here-document 판정을 `ladoQuotedHereDocument` 로 다시 했다. 둘 다 `domain.LadoKnowledgeCommandMatches` 를 부르게 바꿨다(동작은 같다: 구분자 한 번·마지막, `\r` 거절). `ladoQuotedHereDocument` 는 `plan submit` 에만 남는다.
2. **쓰지 않는 상수**(prompts ↔ domain). `plan_text_knowledge.go` 의 `knowledgeHeredoc` 이 domain 예시로 옮긴 뒤 쓰이지 않아 lint 가 걸렸다(garden 파트 보고). 지웠다.
3. **화면 주석이 서버와 달랐다**(frontend ↔ store). `lib/lado.ts` 의 `restoreLadoKnowledgeArchive` 주석이 "보관 리비전이 없으면 404" 라고 했지만 저장소는 `LADO_KNOWLEDGE_CHANGED`(409)를 돌려준다. 주석을 고쳤다.

4. **ADR 번호 충돌**(계획 ↔ main). 계획은 `adr/0014-knowledge-archive-and-gardener.md` 를 정했는데, PR 을 연 뒤 병합된 #110 이 `adr/0014-chat-retention.md` 를 썼다. main 을 병합하면서 새 ADR 을 LJY 포크의 다음 번호로 옮기고 코드 주석·TDD·ADR 0010·이 기록의 참조를 고쳤다(이 포크에서는 다시 0017 로 옮겼다, 이슈 #94). specgen 의 `ladoOperations` 목록과 TDD §15 도 #110 의 줄과 함께 두도록 충돌을 풀었다.

`lado:` 접두를 보는 다른 곳도 확인했다(계획 17단계). `ParseLadoRunClientRequestID` 는 정원사 id 를 실행으로 읽지 않으므로 사용량(ladousage)·실행 규칙 스냅숏·파트 grant·통합 노트 목록 모두 정원사를 실행으로 잡지 않는다. 워커 감시의 계획 워커 목록은 `lado:plan/` 만 본다. `lado_chrome`(`IsLadoWorkerClientRequestID`, `lado:` 접두 전체)은 정원사를 계획 워커처럼 "LADO 워커" 로 묶어 그 설정을 따르게 하는데, 실행으로 보는 것이 아니고 정원사 훅이 Chrome 도구를 허용하지 않으므로 문제가 없다.

### 파트 경로 밖 변경

| 경로 | 누가 | 처리 |
| --- | --- | --- |
| `backend/internal/service/ladoqueue/prompt_branch_test.go`, `prompt_mr_test.go`, `prompt_plan_file_test.go`, `prompt_review_test.go` | prompts | 둠. `integrationPrompt` 에 notes 인자가 생겨 호출에 `nil` 만 더했다 |
| `frontend/src/renderer/components/lado/LadoProjectSection.test.tsx` | frontend | 둠. 지식 응답 타입에 `archived`·`garden` 이 생겨 픽스처에 더했다(타입검사) |

## 데몬 배선 (17단계)

- `daemon/lado_wiring.go` `wireLado`: 지식 저장소가 `ladogate.Gardens` 이면 `gate.SetGardens` 로 넣는다. 없으면 정원사 spawn 은 모두 `LADO_GARDENER_REQUIRED` 로 거절된다.
- `daemon/lado_plans_wiring.go` `ladoWorkDeps.knowledge`(`ladotask.Gardens` + `ladoqueue.Knowledge`): `wireLadoWork` 가 `ladotask.Deps.Gardens` 와 `ladoqueue.Deps.Knowledge` 에 넣는다. `daemon.go` 가 같은 `ladoKnowledge` 를 넘긴다. 프로젝트 목록은 루프가 `Deps.Projects`(데몬의 store)를 `ListProjects` 로 단언해 읽는다.
- `daemon/lado_knowledge_wiring.go`: `*ladoknowledge.Service` 가 두 인터페이스를 만족하는지 컴파일 단언을 둔다.
- 컨트롤러의 `LadoKnowledgeService` 확장은 api 파트가 했고 `*ladoknowledge.Service` 가 그대로 맞아 배선 변경이 없다.

### 교차 테스트

- `cli/lado_knowledge_cross_test.go` `TestLadoKnowledgeInstructionsPassTheirHooks`: ladotask 가 실제로 그리는 오케스트레이터·실행 워커·계획 설계자의 지식 절과 정원사의 지식 절·역할 절에서 모든 `sh` 명령 블록을 꺼내 정원사 훅 판정에 넣고, 설계자 블록은 계획 워커 훅 판정에도 넣는다. 정원사 지시문에 domain 의 모든 명령 예시가 있는지도 본다.
- `ladotask/garden_test.go` `TestGardenerMessagesShowTheDomainReportCommand`: 정원사 첫 메시지와 알림의 명령 블록이 domain 의 garden-report 예시 그대로이고, 첫 메시지가 run 의 변경 상한을 적는지 본다.
- `daemon/lado_knowledge_garden_wiring_test.go` `TestWireLadoGatesKnowledgeGardenersOnTheirRun`: 실제 sqlite 저장소·git 저장소·지식 저장소로 `wireLado` 가 설치한 게이트가 시도 시작 전·다른 시도·세션 기록 뒤의 정원사 spawn 을 거절하고 시작 중인 시도만 허용하며, 정원사 세션을 읽기 전용으로 보는지 본다.

## 문서 (18단계)

- 새 ADR(계획의 0014 는 #110 이 썼고, 이 포크에서는 0017): [adr/0017](../LJY-PRD/adr/0017-knowledge-archive-and-gardener.md)(결정, 기본값 근거 표, 워크스페이스 규칙, 대안).
- ADR 0010 의 Out of scope 에서 "merging duplicate or stale notes" 를 빼고 새 ADR(이 포크에서는 0017)을 가리켰다.
- TDD §4.5(지식 폴더의 새 파일), §5.1(보관·합치기·되돌리기·확인, 목차 우선순위, 정원사), §13(라우트 3줄), §15(#113 기록).

## 리뷰 반영

- **LADO 모드가 꺼진 프로젝트의 실행이 영원히 대기하며 다른 프로젝트의 자동 정리를 막았다**(PR #117 리뷰). 지식 카드는 LADO 모드와 상관없이 그려지고 `RequestGardenRun` 이 모드를 보지 않아, 모드가 꺼진 프로젝트에 `requested` 실행이 생겼다. 루프는 그 실행을 `lado_mode_off` 로 대기만 시켰고(시간 초과는 세션이 있는 실행에만 걸림), 진행 중 실행이 있으면 다른 프로젝트를 묻지 않았다. 고친 것: `RequestGardenRun` 이 LADO 모드가 아닌 프로젝트를 `LADO_KNOWLEDGE_NOT_LADO_PROJECT` 로 거절하고, 요청 뒤 모드가 꺼진 실행은 루프가 실패 코드 `lado_mode_off` 로 끝낸다(설정 읽기 실패는 다음 패스에 다시 본다). 카드의 "지금 정리" 는 모드가 꺼져 있으면 비활성이고 이유를 보인다. 테스트: `TestGardenRunNeedsLadoMode`(ladoknowledge), `TestGardenAsksEachProjectEveryHalfHour` 가 모드가 꺼진 실행이 끝난 뒤 다른 프로젝트의 실행이 요청·시작되는지 본다(ladotask), 카드 vitest.

## 후속

- 새 오류 코드(`LADO_KNOWLEDGE_UNCHECKABLE`·`INVALID_GARDEN`·`GARDEN_LIMIT`·`GARDEN_CLOSED`, `LADO_GARDENER_REQUIRED`)의 앱 문구: `lib/lado-errors.ts` 가 계획 경로 밖이라 지금은 데몬 메시지를 그대로 보인다.
- 정원사 전용 모델 단계, 워크스페이스 프로젝트의 저장소별 신선도 비교(계획의 남은 질문).
- 실제 앱에서의 카드 확인은 하지 않았다(vitest·타입검사로 확인).

## 검사

전체 결과는 PR 설명에 적는다.
