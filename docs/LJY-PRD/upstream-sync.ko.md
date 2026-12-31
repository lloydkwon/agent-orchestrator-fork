# 원본 정식판 동기화 절차

- 대상: 원본 저장소 `OrchestratorInc/agent-orchestrator` 의 정식판을 이 포크(`lloydkwon/agent-orchestrator-fork`)에 받는 사람과, 그 일을 하는 LADO 워커
- 관련: [TDD.md §1.4](TDD.md#14-upstream-sync)(영어 요약), 이슈 #62(LADO 가 동기화 PR 을 알아보고 merge commit 으로 병합한다), 이슈 #63(첫 동기화 v0.15.8)
- 사실을 확인한 날: 2026-12-01. 무엇으로 확인했는지는 맨 끝 «확인 기록»에 적었다. 첫 동기화(v0.15.8, 2026-12-02)에서 정한 규칙(i18n, 워크플로)과 그 기록은 §3·§5·§11 에 더했다.

## 한눈에 보기

- 원본의 **정식판 태그**(`vX.Y.Z`)만 받는다. nightly·rc 는 받지 않는다. 주 1회쯤 최신 정식판을 받는다.
- 원본은 받기만 하는 원격 `inc` 로 읽는다. 원본 태그는 `refs/remotes/inc/tags/` 에 두고, 우리 태그(`refs/tags`)와 섞지 않는다.
- 우리 `main` 에서 갈라진 브랜치에 태그를 `git merge --no-ff` 로 합쳐 PR 을 연다. 이 PR 을 «동기화 PR»이라 부른다.
- LADO 는 동기화 PR 을 커밋 구조로 알아보고, 통합 승인 뒤 **merge commit** 으로 병합한다. 다른 PR 은 지금처럼 squash 로 병합한다.
- 동기화 PR 은 squash·rebase 하지 않는다. squash 하면 main 의 역사에 원본 커밋이 부모로 남지 않아, 다음 동기화 때 같은 충돌을 처음부터 다시 푼다.
- 검토는 전체 diff 가 아니라 세 가지로 한다: 우리 커밋, 우리 merge 의 충돌 해결, 마지막 동기화 병합 뒤의 diff(§4.4).
- 다른 작업을 먼저 병합하고, 동기화 PR 은 마지막에 승인한다(§4.7).
- 원본 워크플로의 작업은 지우지 않는다. 이 포크에서 돌리지 않을 작업은 `if:` 앞에 `false && ` 를 붙여 끄고, 필수 검사 `build-test` 는 `go.yml` 이 직접 돌아 낸다(§3 의 6단계).
- i18n 은 키 단위 3방향 합치기다. 원본이 지운 키는 우리 코드가 더 부르지 않을 때만 지우고, 모든 로캘이 en 의 키를 다 갖춘다(§3 의 5단계).

## 1. 기준: 원본 정식판 태그

정식판 태그는 이름이 정규식 `^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$` 에 맞는 태그다. 예: `v0.15.8`.

원본에는 정식판이 아닌 태그도 `v` 로 시작한다. 다음은 원본에 실제로 있는 이름이다.

| 이름 예 | 종류 |
|---|---|
| `v0.15.8-rc.1` | rc |
| `v0.15.7-nightly.202611242308`, `v0.0.0-nightly-406b26e8373e3c07db5ad8a48ee8002f4ebf19a7` | nightly |
| `v0.11.1-pr2863.202607311655` | PR 시험 빌드 |

정식판만 받는 이유는 셋이다.

1. 원본 팀은 `main` 에 아무 때나 있는 코드가 아니라 고른 시점의 코드를 정식판으로 낸다. v0.15 까지는 `main` 과 따로 만든 판이었다. v0.15.8 릴리스 노트에 든 PR #9251 의 설명은 «It does **not** promote `main`, because several features on `main` are not ready to ship.» 이다. v0.15.8 의 중심인 이 PR 은 정식판 v0.15.6 위에 `main` 의 수정 71개를 `cherry-pick -x` 로 얹었다. **v0.16.0(2026-12-12)부터는 원본 `main` 을 통째로 올려 정식판을 낸다.** v0.15.10 과 v0.16.2 사이의 비병합 커밋 1,089개 가운데 원본 `main` 에 없는 것은 5개뿐이다. 그래서 준비가 덜 된 기능(v0.16 의 Orchestrator V2·서브에이전트·다른 컴퓨터로 옮기기)도 함께 들어오고, 동기화 하나의 크기가 v0.15 때보다 크다. LADO 와 부딪히는 새 기능은 이 포크에서 막거나 끈다(§11 의 v0.16.2 목록).
2. 정식판 태그는 앞 정식판을 모두 품는다. `git merge-base --is-ancestor` 로 v0.15.5 → v0.15.6 → v0.15.8 이 차례로 조상임을 확인했다(v0.15.7 도 v0.15.8 의 조상이다). 그래서 정식판을 몇 개 건너뛰어도 최신 정식판 하나만 합치면 된다.
3. 정식판은 자주 나온다. 태그 커밋 날짜로 2026-11-13(v0.15.0)부터 11-28(v0.15.8)까지 아홉 개다. 나올 때마다 받지 않고, 주 1회쯤 그때의 최신 정식판을 받는다.

**태그 이름이 아니라 커밋으로 본다.** 원본은 같은 커밋에 정식판 태그와 rc·nightly 태그를 함께 붙이기도 한다.

- `v0.15.8-rc.1` 과 `v0.15.8` 은 같은 커밋 `5e44c43ff` 다.
- `v0.11.0` 과 `v0.10.4-nightly.202607280518` 은 같은 커밋 `a10c98c80` 이다.

LADO 는 합친 커밋이 어떤 정식판 태그의 커밋과 같은지로 판정한다(§4.1). 그래서 rc 이름으로 합쳐도 그 커밋에 정식판 태그가 붙어 있으면 그 정식판의 동기화로 판정하고, 기록에는 정식판 이름을 적는다. 한 커밋에 정식판 태그가 여럿이면 버전이 가장 높은 이름을 적는다. 정식판 태그가 붙지 않은 rc·nightly 커밋을 합친 PR 은 동기화 PR 이 아니다. 절차에서는 헷갈리지 않게 늘 정식판 이름으로 합친다.

## 2. 원격 `inc`

`inc` 는 원본 저장소를 받기만 하는 원격이다. 원본 체크아웃(worktree 가 아닌 저장소)의 `.git/config` 에 사람이 한 번 설정하면, 모든 worktree 가 함께 쓴다. 이 기계에는 2026-12-01 에 이미 설정돼 있다.

설정 명령:

```bash
git remote add -t main --no-tags inc https://github.com/OrchestratorInc/agent-orchestrator.git
git config remote.inc.pushurl no_push
git config --add remote.inc.fetch '+refs/tags/v*:refs/remotes/inc/tags/v*'
```

- `-t main` 은 fetch refspec 을 `+refs/heads/main:refs/remotes/inc/main` 하나로 둔다. 원본의 다른 브랜치는 받지 않는다.
- `--no-tags` 는 `remote.inc.tagOpt` 를 `--no-tags` 로 둔다. 그래서 원본 태그가 `refs/tags` 로 들어와 우리 태그와 섞이지 않는다.
- `pushurl no_push` 때문에 `git push inc …` 는 `fatal: 'no_push' does not appear to be a git repository` 로 실패한다.
- 셋째 줄의 refspec 은 원본 태그를 `refs/remotes/inc/tags/v*` 로 받는다. 정식판만이 아니라 `v` 로 시작하는 rc·nightly 이름도 함께 받는다. 정식판을 고르는 것은 사람과 LADO 가 한다.

설정을 확인하는 명령과 기대하는 출력(줄 순서는 달라도 된다):

```bash
git config --get-regexp '^remote\.inc\.'
# remote.inc.url https://github.com/OrchestratorInc/agent-orchestrator.git
# remote.inc.fetch +refs/heads/main:refs/remotes/inc/main
# remote.inc.tagopt --no-tags
# remote.inc.pushurl no_push
# remote.inc.fetch +refs/tags/v*:refs/remotes/inc/tags/v*
```

위 설정 명령은 임시 저장소에서 돌려 확인했다. 원본 역할의 bare 저장소에 `main`, 다른 브랜치 하나, 정식판·rc·nightly 태그를 두고 `git fetch inc` 를 했다. 그 결과 `refs/remotes/inc/main` 과 `refs/remotes/inc/tags/*` 만 생겼고, `refs/tags` 는 비어 있었고, 다른 브랜치는 받지 않았고, push 는 위 오류로 실패했다.

워커(LADO·AO 세션)는 원격을 더하거나 바꾸지 않는다. 원격 설정은 모든 worktree 가 함께 쓰는 `.git/config` 에 있기 때문이다. 워커는 `git fetch inc` 만 한다.

## 3. 절차

동기화는 LADO 작업으로 한다(이슈 하나 → 계획 → 승인 → 워커 → PR → 통합 승인). 계획에는 바뀌는 보호 경로를 이름으로 적어야 한다(§9). 동기화가 든 빌드를 이 기계에 설치하기 전에는 DB 를 백업한다(§10).

1. **원본을 받는다.**

   ```bash
   git fetch inc
   ```

2. **우리 `main` 에서 브랜치를 가른다.**

   ```bash
   git switch -c sync/upstream-<태그> origin/main
   ```

   LADO 작업에서는 LADO 가 base(`main`)에서 만든 작업 브랜치가 이 브랜치다. 이름은 LADO 가 정한다. LADO 의 판정은 브랜치 이름을 보지 않으므로, `sync/upstream-<태그>` 는 손으로 할 때 권하는 이름일 뿐이다.

3. **태그를 merge commit 으로 합친다.**

   ```bash
   git merge --no-ff -m "chore(sync): 원본 정식판 <태그>를 합친다" refs/remotes/inc/tags/<태그>
   ```

   - 충돌이 나면 4~6단계대로 푼 뒤 `git add` 하고 `git commit --no-edit` 로 merge commit 을 만든다. `-m` 으로 준 메시지가 남는다.
   - 우리 브랜치에서 태그를 합친다. 그래야 merge commit 의 첫 부모가 우리 브랜치이고, 둘째 부모가 태그 커밋이다. LADO 는 head 의 첫 부모 사슬에 있는 merge 만 보므로(§4.1), 반대로 태그 쪽에서 우리 브랜치를 합치면 동기화로 판정되지 않는다.
   - 동기화 브랜치는 rebase 하지 않는다. rebase 하면 원본 커밋이 우리 커밋으로 다시 쓰이고 동기화 병합이 사라진다. main 을 다시 받을 때도 `git merge origin/main` 으로 받는다.
   - merge commit 은 커밋 메시지 검사에서 판정하지 않는다(`--no-merges`). 그래도 이 저장소의 규칙대로 한국어로 쓴다.

4. **생성 파일은 손으로 합치지 않는다.** 다음 파일은 충돌이 나면 한쪽을 택한 뒤 다시 생성한다([TDD.md §1.3](TDD.md#13-generated-files)).
   - `backend/internal/httpd/apispec/openapi.yaml`
   - `frontend/src/api/schema.ts`
   - `frontend/src/renderer/routeTree.gen.ts`
   - `backend/internal/storage/sqlite/gen/*`
   - `frontend/src/main/tray-catalog.generated.ts`(로캘 JSON 에서 만든 트레이·확인 창 글 목록)

   ```bash
   git checkout --theirs -- <생성 파일>   # 또는 --ours, 어느 쪽이든 된다
   npm run sqlc                                          # 1. 쿼리 코드(gen/)
   (cd backend && go build ./... && go vet ./...)        # 2. 백엔드가 빌드돼야 3이 돈다
   npm run api                                           # 3. openapi.yaml, schema.ts
   (cd frontend && node scripts/sync-tray-catalog.mjs)   # 4. 5단계의 i18n 을 합친 뒤에
   ```

   순서는 sqlc → Go 빌드 → api → 트레이다. `npm run api` 의 첫 단계(`api:spec`)는 백엔드를 컴파일해 명세를 쓰므로(`go generate ./internal/httpd/apispec/...`), 충돌을 막 푼 백엔드가 빌드되지 않으면 실패한다. sqlc 는 Go 빌드 없이 돌고, 그 결과(`gen/`)가 있어야 백엔드가 빌드된다. v0.16.3 에서는 2에서 원본이 지운 기능(봇)을 부르던 포크 훅을 걷어 낸 뒤에야 3이 돌았다. 단계마다 커밋을 따로 둔다.

   `routeTree.gen.ts` 는 렌더러 빌드 때 TanStack 라우터 플러그인이 다시 만든다(`frontend/vite.renderer.config.ts` 의 `generatedRouteTree`). 트레이 목록은 로캘 JSON 에서 만드므로 5단계 뒤에 만든다. 어긋나면 `tray-catalog.test.ts` 가 실패한다. 다시 만든 결과는 merge commit 과 따로 우리 커밋으로 남긴다.

5. **i18n JSON 은 키 단위 3방향 합치기로 만든다(두 쪽 키의 합집합).** 대상은 `frontend/src/renderer/i18n/*.json` 이다. 글자 충돌을 손으로 풀지 않고, 로캘 파일마다 base(merge-base), 우리(`origin/main`), 원본(태그) 세 판을 `git show` 로 읽어 키마다 정한다.
   - LADO 키(`lado.` 로 시작)는 우리 값을 쓴다.
   - 두 쪽 값이 같으면 그 값이다. 한쪽만 바꾸거나 더한 키는 그쪽 값이다.
   - 두 쪽이 서로 다르게 바꾼 키는 원본 값이다. 다만 `ko.json` 은 우리가 한국어 기본으로 값을 손봤으므로(TDD §1.2 의 i18n 행, §11) 두 값을 비교해 고르고 목록을 남긴다. v0.15.8 에서는 66개였고, 대부분은 원본이 제품 이름(«Agent Orchestrator»·«AO» → «Orchestrator»)만 바꾼 키라 우리 한국어 값에 같은 이름 바꾸기를 했다.
   - **원본이 지운 키**(base·우리에 있고 원본에 없음)는 우리 코드가 더 부르지 않을 때만 따라 지운다. 작업 트리의 `frontend/src`(로캘 JSON 밖)·`frontend/scripts` 에서 키 글 그대로, 복수형 꼬리(`_one`·`_other` 등)를 뗀 이름으로, 키를 글자로 이어 만드는 곳이 있으니 앞부분(접두어)으로도 찾는다. 찾으면 우리 값으로 남긴다. 원본 코드가 더 쓰지 않는 키를 남기면 로캘마다 죽은 키가 쌓이고, 원본 시험은 모든 로캘이 en 의 키를 갖출 것만 요구해 지워도 결과가 같다. 코드 충돌을 다 푼 뒤 한 번 더 돌린다. 코드가 바뀌어 남길 키가 줄어든다. v0.15.8 에서는 처음에 지운 키 320개·남긴 키 15개였고, 코드 충돌을 푼 뒤 5개가 더 빠져 지운 키 325개·남긴 키 10개가 됐다.
   - 우리가 지운 키를 원본이 갖고 있으면 원본 값이다.
   - 키 순서는 원본 순서, 그 뒤에 원본에 없는 우리 키, 마지막에 LADO 키다. 들여쓰기는 탭이다.
   - **로캘은 원본을 따른다.** 우리 `main` 에는 8개(de·en·es·fr·ja·ko·pt-BR·zh-CN)가 있었고, v0.15.8 에서 `ru.json`·`tr.json` 이 더해져 10개다. 원본 `frontend/src/renderer/i18n/instance.test.ts` 는 모든 로캘이 en 의 모든 키를 비지 않은 값으로 갖고, 복수형 키는 그 로캘의 복수형 범주(`Intl.PluralRules(<로캘>).resolvedOptions().pluralCategories`)를 모두 갖출 것을 요구한다. 그래서 합친 en 에 있는데 로캘에 없는 키(새 로캘의 LADO 키와 우리가 더한 다른 키)는 en 값으로 채운다. 빠진 복수형 범주는 en 의 `_other` 값으로 채운다(ru 는 `_one`·`_few`·`_many`·`_other`, es·fr·pt-BR 의 `_many` 와 같은 관례). v0.15.8 에서 ru 에 2,020개, tr 에 1,912개를 채웠다. LADO 키는 ko 밖의 로캘에서 영어 값이다.
   - 자리표시자(`{{이름}}`)는 모든 로캘에서 en 과 같아야 한다(복수형 키는 `count` 를 더해도 된다).
   - v0.15.8 에서는 이 규칙을 저장소 밖 Node 스크립트로 적용했다. 스크립트는 잰 로캘 수(10이 아니면 실패)와 키 수, 지운 키·남긴 키·고른 키 수를 출력하고, 세 목록은 PR 설명에 적는다.

6. **우리 CI 와 LADO 연결 줄을 지킨다.**
   - `.github/workflows/go.yml` 의 필수 검사 `build-test` 작업과, `ci.yml`·`cli-e2e.yml`·`frontend.yml`·`go.yml` 의 `LADO fork` 수정을 지킨다(TDD §1.2 의 `.github/workflows/*` 행).
   - 원본 파일 안의 LADO 연결 줄(훅)을 지킨다. 목록은 [TDD.md §1.2](TDD.md#12-hook-lines-in-shared-files) 표다. 충돌은 대개 이 줄에서 난다.
   - `CLAUDE.md` 의 첫 줄 `@AGENTS.md` 와 그 뒤 빈 줄(#95)을 지킨다. Claude Code 는 저장소에 `CLAUDE.md` 가 있으면 `AGENTS.md` 를 읽지 않아서, 이 가져오기 줄이 있어야 세션이 시작할 때 `AGENTS.md` 를 받는다. 원본 `CLAUDE.md` 에는 이 줄이 없고 «Read and follow `AGENTS.md`» 링크 문장만 있다. 원본이 `CLAUDE.md` 를 바꿔도 이 줄은 맨 위에 남기고, 합친 뒤 `test "$(head -n 1 CLAUDE.md)" = "@AGENTS.md"` 로 확인한다.
   - 원본이 새로 더한 워크플로는 §5 의 규칙을 따른다.
   - **워크플로 파일은 원본 판 위에 우리 수정을 얹는다. 원본 작업은 지우지 않고, 돌리지 않을 작업은 `if:` 의 원본 조건 앞에 `false && ` 를 붙여 끈다.** 원본 조건 글이 남아 있어 다음 동기화의 충돌이 작다. 지우지 않는 까닭은 원본의 `config` 차선 시험이 워크플로 글을 읽기 때문이다. `scripts/ci-lanes.test.mjs` 는 `ci.yml`·`frontend.yml` 에 차선마다 `'<차선>')` 글이 있는지, `scripts/ci-sharding.test.mjs` 는 `go.yml` 의 `backend-core`·`storage-race` 와 `frontend.yml` 의 `vitest` 덩어리(조각 수, `timeout-minutes`, Test 단계)를 본다. 작업을 지우면 이 시험이 실패해 `ci-ok` 가 늘 빨갛다. `ci-sharding.test.mjs` 는 storage 패키지 목록을 워크플로 글에서 잘라 읽으므로, 포크가 기본값을 준 그 한 자리의 식만 시험에서도 맞췄다(`LADO fork` 주석).
   - v0.15.8 부터 원본의 `go.yml`·`cli-e2e.yml`·`frontend.yml`·`mobile.yml` 은 `on: workflow_call` 만 가진 재사용 워크플로이고, 새 `ci.yml` 이 `scripts/ci-lanes.mjs` 로 차선을 골라 이들을 부른 뒤 `ci-ok` 가 결과를 모은다. 원본 `go.yml` 에는 `build-test` 가 없다. 재사용 워크플로 안의 작업은 검사 이름이 `go / build-test` 가 되어 필수 검사 `build-test` 와 맞지 않으므로, 이 포크는 네 파일을 이렇게 맞춘다.

     | 파일 | 이 포크의 수정 |
     |---|---|
     | `go.yml` | `workflow_call` 옆에 push(`main`)·pull_request 트리거와 `concurrency` 를 더해 직접 돈다. 첫 작업 `go-changes` 가 PR 의 Go 경로 변경을 판정한다(`git diff --name-only --no-renames HEAD^1 HEAD`, 경로는 `scripts/ci-lanes.mjs` 의 `LANES.go` 에 `go.yml`·`.github/actions/` 를 더한 것, push 에서는 늘 참). `backend-core`·`storage-race`·`lint`·`codegen-drift` 에 `needs: go-changes` 와 `if` 를 단다. `windows-workspace` 는 `if: false && inputs.windows`. v0.16.2 부터 원본의 `backend-core`·`storage-race` 는 돌릴 패키지와 조각을 `workflow_call` 입력으로 받고, 입력이 비면 작업을 건너뛴다. 직접 도는 이 파일에서는 입력이 늘 비므로 두 작업의 `if` 를 포크의 `go-changes` 조건으로 바꾸고, 입력을 읽는 자리마다 원본의 전체 목록을 기본값으로 준다(`inputs.core_shards \|\| '[0,1,2]'`, `inputs.core_packages \|\| 'all'`, storage 패키지 목록). 한쪽만 고치면 작업이 건너뛰어져 `build-test` 가 빨갛거나 시험 없이 초록이 된다. `build-test` 는 `if: always()`, `needs: [go-changes, backend-core, storage-race, lint, codegen-drift]` 로, Go 가 안 바뀌었으면 넷이 모두 skipped, 바뀌었으면 넷이 모두 success 일 때 성공한다. ci-lanes 결과로 판정하지 않는 것은 초안 PR 에서 차선이 비어 `build-test` 가 시험 없이 통과할 수 있기 때문이다. `storage-race` 의 시험 단계에 `GO_TEST_PARALLEL_TIMEOUT: 20m` 을 주고, 원본 `.github/scripts/go-test-parallel.sh` 는 그 값을 조각마다의 `-test.timeout` 으로 쓴다(없으면 원본의 10m). 포크의 sqlite 패키지는 LADO 시험이 약 210개 더 있어 조각마다 7.4~9.8분 걸렸다 |
     | `ci.yml` | `go` 작업만 `if: false && contains(…, 'go')` 로 끈다(같은 시험이 두 번 돌지 않게). `ci-ok` 의 `needs` 에는 남긴다(skipped 는 통과로 센다). 나머지 차선(frontend·cli-e2e·mobile·config)은 원본 그대로 돈다 |
     | `frontend.yml` | macOS 작업 `mac-update-helper`·`mac-dmg-layout` 을 `if: false && …` 로 끈다(#38) |
     | `cli-e2e.yml` | `native` 의 `os` 를 `[ubuntu-latest]` 하나로 둔다. 원본은 `inputs.native`(main push 의 `full=true`)이면 세 OS 를 고른다 |
     | `mobile.yml` | 원본 그대로(ubuntu 하나) |

     `.github/actionlint.yaml` 은 우리 파일이다. actionlint v1.7.7 이 원본의 러너 이름 `macos-26-intel` 을 몰라서 `self-hosted-runner.labels` 로 적었다.
   - 이 구조 때문에 CI 검사 이름이 v0.15.8 동기화에서 바뀌었다: `chat-race`·`session-store-race`·`sqlite-race` → `storage-race`, `sqlc-drift`·`api-drift` → `codegen-drift`, Frontend 의 `test` → `frontend / typecheck`·`frontend / vitest` 등, 그리고 `ci-ok`. 필수 검사 `build-test`·`lado/integration` 의 이름은 그대로다. 원본이 gofmt·build·vet 를 `lint` 작업으로 옮겨서 `build-test` 가 `lint` 를 묶고, 그래서 golangci-lint 와 생성 파일 drift 실패도 병합을 막는다.
   - 원본이 지운 우리 CI 파일(v0.15.8 에서는 `cloud-build-test` 작업과 `.github/` 아래의 `sqlite-race-shard.sh`·`sqlite-race-weights.tsv`)은 다시 들이지 않는다. `cloud/` 는 원본이 비공개 저장소로 옮겼고, sqlite race 조각 나누기는 원본 `storage-race`(`.github/scripts/go-test-parallel.sh`)가 맡는다.
   - **hooks lint 의 기준 커밋을 올린다.** v0.16.3 부터 `ci.yml` 의 `hooks-lint` 작업이 `npm run lint:hooks` 를 돈다. 이 검사는 기준 커밋에 없던 발견만 실패로 본다. 동기화 PR 에서는 원본 판 자신의 발견이 포크 `main` 에 없던 새 발견으로 잡힌다(v0.16.3 에서 14건). 그래서 `frontend/package.json` 의 `lint:hooks` 는 포크 래퍼 `frontend/scripts/lado-lint-ratchet.mjs` 를 부른다. 래퍼는 보통 기준으로 먼저 돌고, 실패하면 포크가 마지막으로 합친 원본 판(`UPSTREAM_RELEASE`)을 기준으로 한 번 더 돌아 그 판에도 없던 발견만 실패로 본다. **동기화마다 `UPSTREAM_RELEASE` 를 합친 태그의 커밋으로 올린다.** 올리지 않으면 새 판이 들인 발견이 다시 새 발견으로 잡힌다.
   - **지시문 골든 값은 원본 태그 코드로 계산한다.** `session_manager/prompt_test.go` 의 `goldenOrchestratorPromptSHA256`·`goldenWorkspaceOrchestratorSHA` 는 포크의 시험이고, 값은 LADO 가 아닌 세션의 지시문이 원본과 글자 하나 다르지 않다는 근거다. 원본에는 이 시험이 없다. 태그의 `backend/` 를 저장소 밖에 풀고(`git archive <태그> backend | tar -x -C <임시 폴더>`) `package sessionmanager` 의 임시 시험으로 같은 구성의 sha256 을 찍어 구한다. HEAD 의 값이 그것과 다르면 포크 문장이 샌 것이므로 값을 맞추지 말고 새는 자리를 찾는다. 원본이 지시문에 더한 문장은 하나씩 읽고 LADO 규칙과 어긋나는 것만 `lado_prompt.go` 의 목록(`ladoOrchestratorEdits`·`ladoWorkerOmits`·`ladoWorkerEdits`)에 더한다(TDD §5.1).

7. **시험을 돌린다.** 기준은 PR head 의 CI(`build-test`, `ci-ok`, `public-boundary`)이고, 로컬에서도 같은 명령을 돈다.

   ```bash
   # backend: 세션의 AO_*·CLAUDE* 환경변수를 지우고 돈다. -json 으로 통과·실패·skip 수를 센다.
   (cd backend && go build ./... && go vet ./...)
   (cd backend && env $(env | grep -oE '^(AO_|CLAUDE)[A-Za-z0-9_]*' | sed 's/^/-u /') go test -count=1 -json ./... > /tmp/go-test.json)
   (cd backend && go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0 run ./...)
   (cd backend && go vet -race ./...)
   npm run sqlc && npm run api && git diff --exit-code   # 생성 파일 drift
   (cd frontend && node scripts/sync-tray-catalog.mjs) && git diff --exit-code
   npm run frontend:typecheck
   (cd frontend && for n in 1 2 3 4; do LC_ALL=C.UTF-8 LANG=C.UTF-8 TZ=UTC npx vitest run --config vite.renderer.config.ts --shard=$n/4 || exit 1; done)
   (cd frontend && npm run lint:design && npm run lint:hooks && npm run lint:types && npm run lint:deps)
   node --test scripts/ci-lanes.test.mjs scripts/ci-go-affected.test.mjs scripts/ci-sharding.test.mjs scripts/create-migration.test.mjs scripts/ci-test-delta.test.mjs scripts/audit-shipped-deps.test.mjs
   node scripts/check-doc-links.mjs
   bash scripts/check-public-boundary.sh
   test "$(head -n 1 CLAUDE.md)" = "@AGENTS.md"
   ```

   - **초안 PR 에서는 CI 차선이 돌지 않는다.** `scripts/ci-lanes.mjs` 는 초안 PR 의 차선을 비운다. 그래서 `ci.yml` 의 frontend·cli-e2e·mobile·hooks-lint·config 가 건너뛰어지고 `ci-ok` 가 초록이어도 근거가 못 된다. 직접 도는 `go.yml`(`build-test`)과 `doc-links`·`public-boundary`·`security-audit.yml` 은 초안에서도 돈다. 동기화는 초안으로 열어 단계마다 올리되 그동안에도 이 넷의 결과를 본다. v0.16.3 에서는 초안 때의 `build-test` 가 조용히 깨진 LADO 동작 둘을 먼저 잡았다(§11). 리뷰 요청과 완료 보고는 ready 로 바꾼 head 에서 차선이 skipped 가 아니라 통과인 것을 본 뒤에 한다.
   - `node scripts/check-doc-links.mjs`(v0.16.3 부터, CI 의 `doc-links`)는 Markdown 의 링크·백틱 안 저장소 경로·`npm run` 이름이 실제로 있는지 본다. **깨끗한 체크아웃에서 돌린다**(`git worktree add --detach "$(mktemp -d)" HEAD`). 세션의 worktree 에는 Orchestrator 가 써 넣은 무시 파일이 있어, 저장소에 없는 경로가 통과한다. 포크의 작업 기록(`docs/work-history/`)과 ADR(`docs/LJY-PRD/adr/`)은 원본의 `docs/adr/` 처럼 그때의 파일 이름을 적으므로 경로 검사에서 뺐다(스크립트의 `LADO fork` 줄).
   - config 시험 여섯 가운데 `audit-shipped-deps.test.mjs` 는 npm 이 깔린 자리의 `semver` 를 읽는다(`npm root -g`). 이 기계는 npm 의 prefix 가 `~/.local` 이라 못 찾으므로 `npm_config_prefix=/usr` 를 붙여 돈다.
   - `npm run lint:design`(v0.16.3 부터 CI 의 frontend 차선)은 파일·규칙 쌍마다의 건수를 `frontend/design-lint-baseline.json` 과 맞대고, 기준선보다 많아도 적어도 실패한다. LADO 화면이 걸리면 기준선을 올리거나 LADO 파일을 더하지 않고 클래스를 고친다. 포크 변경으로 원본 파일의 건수가 원본보다 적어지면 `npm run lint:design -- --update` 로 그 줄만 내린다(v0.16.3 에서 다섯 줄). 백엔드의 층 규칙(golangci-lint 의 `depguard`)도 예외를 더하지 않고 의존을 주입해 푼다.

   - **백엔드가 빌드되면 전체 `go test ./...` 를 바로 한 번 돌린다.** 충돌 없이 합쳐진 원본 변경이 LADO 동작을 조용히 바꾼 것은 훅 건수(TDD §1.2)로는 안 보이고 포크 시험만 잡는다. v0.16.3 에서는 둘이었다(§11): 원본이 관측기의 세션 읽기를 살아 있는 세션만으로 좁혀 보존 세션의 PR 을 읽지 않게 된 것, 원본이 OpenCode 에 계정을 들여 LADO 계정 키가 생긴 것. 결정별 수정을 다 한 뒤에야 전체를 돌려 늦게 알았다.
   - **프런트엔드 타입 검사가 통과하면 전체 vitest 도 바로 한 번 돌린다.** 초안 PR 에서는 frontend 차선이 돌지 않아, 병합이 깬 화면 시험은 ready 로 바꿀 때까지 CI 에 안 보인다. v0.16.3 에서는 27건이 실패했다(§11): 충돌 없이 합쳐져 조용히 깨진 동작 한 곳(시험 3건), 충돌을 풀며 낸 실수 한 곳(1건), 원본이 문구·구조를 바꿔 기대가 낡은 포크 시험 20건, 포크의 링크 규칙과 반대로 쓴 원본의 새 시험 2건, 부하 탓 1건. 실패한 파일만 다시 돌려 부하 탓을 먼저 걸러 낸다.
   - **`cli-e2e` 차선의 시험은 `-tags e2e` 가 있어야 돈다.** 태그 없는 `go test ./...` 에는 들지 않는다: `go test -tags e2e -count=1 -run '^TestE2E_' ./internal/cli/...`. 네트워크를 막은 이름공간에서는 `TestE2E_DoctorDoesNotTouchTheStore` 가 GitHub 토큰 확인에서 실패하므로 네트워크가 있는 채로 돈다.
   - mobile 차선은 `cd packages/mobile && npm ci && npm run typecheck && npm test`, product-ui 는 저장소 루트의 `npm run product-ui:check` 다. 포크가 이 두 패키지를 거의 고치지 않아도 `packages/shared` 의 포크 변경이 닿는다.
   - **renderer-smoke 차선도 로컬에서 한 번 돈다**: `cd frontend && CI=true AO_SMOKE_BUILT=1 AO_E2E_PORT=<빈 포트> npm run test:e2e:renderer -- --workers=4`. 이 차선은 `@T0`·`@P0` 표시가 붙은 시험만 돈다(`--grep`). 표시 없는 시험은 원본 CI 도 돌리지 않아 원본 태그에서도 여럿 실패하므로 판정에 쓰지 않는다. Playwright 가 이 기계의 OS 를 모르면 `npx playwright install chromium` 과 실행에 `PLAYWRIGHT_HOST_PLATFORM_OVERRIDE=ubuntu24.04-x64` 를 함께 준다. 실패는 같은 시험만 원본 태그의 사본(`git worktree add --detach <폴더> refs/remotes/inc/tags/<태그>`, `node_modules` 는 이 worktree 것을 심볼릭 링크)에서 다시 돌려 맞댄다: 사본에서도 실패하면 환경이나 원본 탓이고, 사본에서만 통과하면 포크의 화면 차이(채팅 폭·줄 높이, 링크 규칙)가 원본 시험의 전제를 깬 것이다.
   - **앱과 데몬이 나누는 토큰의 출처가 바뀌었는지 본다**: `git diff <이전 태그> <새 태그> --stat -- frontend/src/main/browser-runtime-token.ts backend/internal/browserruntime`. 사람 확인(presence)의 키는 이 토큰에서 나온다(ADR 0002). 원본이 토큰을 자료 폴더의 `browser-runtime.key` 에서 만들게 바꾼 것(v0.15.8 동기화)은 충돌도 시험 실패도 없이 들어와 v0.16.3 동기화 때에야 드러났다(«확인 기록»).
   - 로컬 실패는 `origin/main` 사본(`git worktree add --detach "$(mktemp -d)" origin/main`)과 태그 사본의 같은 명령 결과와 시험 이름으로 맞대, 이 기계의 환경 탓인 실패와 동기화가 만든 실패를 나눈다.
   - vitest 는 한국어 로캘 셸에서 날짜·통화 표시를 검사하는 시험이 실패하므로 `LC_ALL=C.UTF-8` 를 붙인다.
   - vitest 의 날짜 시험은 시간대도 본다. `TZ=UTC` 를 함께 준다. 전체를 조각으로 나눌 때는 **한 조각씩 차례로** 돌리고 `go test` 와 겹치지 않게 한다. v0.16.2 에서 네 조각을 동시에 돌려 프로세스 64개가 약 23.6GB 를 썼고, 같은 메모리 상한 안에 있던 앱과 데몬이 함께 꺼졌다.
   - 디자인 규칙(`design-system-guard.test.ts`, v0.16 부터)은 `src/renderer` 전부를 훑고 예외 목록이 없다. LADO 화면이 걸리면 시험을 고치지 않고 `DESIGN.md` 의 표에 있는 클래스로 바꾼다.
   - `npm run lint` 는 go test 와 golangci-lint 를 이어 돌아 어느 쪽이 실패했는지 가리기 어렵다. 나눠 돈다.
   - **앱 빌드 단계도 돌린다: `cd frontend && npm run build:acp-runtime && npm run prepackage`.** 원본이 `claude-agent-acp` 를 올리면 포크의 어댑터 패치(`patchClaudeBackgroundTaskReport`)가 자리를 잃어 빌드가 멈춘다. 이 단계를 도는 CI 는 끈 배포용 워크플로뿐이라 PR 의 CI 는 초록인데 설치본 빌드만 실패한다. v0.16.2 에서 그랬다. 이어서 개발 앱을 한 번 띄운다. v0.15.8~v0.16.2 의 `prepackage` 는 tmux 를 소스로 빌드해 yacc(이 기계에서는 conda 환경의 bison)가 있어야 했다. v0.16.3 에서 원본이 tmux 를 걷어 내(`frontend/scripts/` 의 `build-tmux.mjs` 삭제) 더는 필요 없다.
   - `go vet -race ./...` 도 돌린다. 원본은 옛 마이그레이션 시험을 `//go:build !race` 로 경쟁 검사에서 빼서, 그 파일의 도우미를 쓰는 포크 시험이 CI 의 `storage-race` 에서만 컴파일되지 않을 수 있다(`lado_race_helpers_test.go`).

8. **PR 을 연다.**
   - PR 설명 머리말의 변경 수는 원본에서 온 변경을 세지 않는다. 셈 방법은 `.agents/skills/pr-description/SKILL.md` 의 «Upstream sync PRs» 절이다.
   - 설명에 합친 태그, 태그 커밋, 원본 릴리스 노트 링크, 충돌을 푼 파일, 새 워크플로를 어떻게 했는지(§5)를 적는다.

9. **충돌 해결을 검토한다.** LADO 가 리뷰어의 작업 글과 앱의 검증 절에 세 가지 검토 명령을 보인다(§4.4). 사람도 그 가운데 `git show --remerge-diff <merge>` 로 충돌을 어떻게 풀었는지 본다.

10. **통합 승인을 받는다.** 앱의 검증 절 commit_messages 행 아래에 «원본 정식판 <태그> 동기화 · 원본 커밋 N개는 검사에서 뺌 · 승인 뒤 merge commit 으로 병합» 줄이 보이는지 확인하고 승인한다. 다른 작업을 먼저 병합한 뒤에 승인한다(§4.7).

11. **merge commit 으로 병합한다.** 병합은 LADO 의 병합 경로(통합 승인의 «바로 병합», 병합 루프, 앱의 Merge 버튼)가 한다. 이 경로들은 모두 AO 의 병합 함수 하나(`ActionService.Merge`)를 거치고, 승인한 기록이 동기화 PR 이면 merge commit 으로 병합한다. 병합 뒤 확인:

    ```bash
    git fetch origin && git fetch inc
    git merge-base --is-ancestor refs/remotes/inc/tags/<태그> origin/main && echo "태그가 main 의 조상이다"
    ```

    병합됐는데 이 확인이 실패하면 squash 로 병합된 것이다. 다음 동기화 때 같은 충돌을 다시 풀게 되므로 그 사실을 이슈에 남긴다.

## 4. LADO 가 동기화 PR 을 다루는 방법 (#62)

### 4.1 판정 규칙

LADO 는 다음 조건을 모두 만족하는 merge 가 하나라도 있는 PR 을 동기화 PR 로 판정한다.

1. head 의 첫 부모 사슬에 있는 merge 다: `git rev-list --first-parent --merges --parents <merge-base>..<head>`.
2. 첫 부모가 아닌 부모가 대상 브랜치(`refs/remotes/origin/main`)의 조상이 아니다. `origin/main` 을 다시 합친 merge 는 여기서 빠진다.
3. 첫 부모가 아닌 부모가, 원격 `inc` 의 어떤 정식판 태그가 가리키는 커밋과 같다.

이 조건을 만족하는 merge 를 «동기화 병합»이라 부른다. 규칙의 세부:

- **브랜치 이름은 보지 않는다.** 이름이 `sync/upstream-v1.2.3` 이어도 동기화 병합이 없으면 보통 PR 이다.
- **원본 이력 안의 내부 병합은 세지 않는다.** 원본 이력에는 둘째 부모가 옛 정식판인 merge 가 있다. 예: `f36d10e79` «Merge branch 'stable' into release/stable-2026-11-24» 의 둘째 부모 `523efd8ac` 는 `v0.15.5` 다. 이런 merge 는 head 의 첫 부모 사슬 밖에 있어 판정에 들어오지 않는다. 그래서 정식판 태그가 붙지 않은 rc 를 합친 PR 이, 그 rc 이력 안의 내부 병합 때문에 동기화로 잘못 판정되지 않는다.
- **원본의 정식판 태그 커밋도 merge 일 수 있다**(`v0.15.8` = `5e44c43ff`, 부모 둘). 판정은 그 태그 커밋을 합친 우리 merge 만 본다.
- **태그는 원격에서 읽는다.** LADO 는 `git ls-remote --tags inc` 로 원격의 태그와 커밋을 읽고, SHA 가 같아야 원본으로 본다. 로컬 `refs/remotes/inc/tags/*` 는 작업 트리에서 누구나 바꿀 수 있는 ref 라 근거로 쓰지 않는다. 판정에 쓴 원격 URL 은 기록과 앱, 리뷰 메모에 남는다. 이 URL 은 git 이 실제로 접속하는 주소다: `git ls-remote --get-url inc` 로 `url.<base>.insteadOf` 를 펼쳐 읽고, 자격 증명은 뺀다. 태그를 읽은 뒤 같은 주소를 다시 읽어 그사이 바뀌었으면 판정하지 않는다.
- **URL 에 공백, 백틱(`` ` ``), 보이지 않는 문자(줄바꿈·폭 없는 공백 등)가 있으면 판정하지 않는다.** URL 은 리뷰어 작업 글에 들어가기 때문이다. 이때 commit_messages 는 «검증 중»으로 기다리고 리뷰 메모는 붙지 않는다.
- **원격 `inc` 가 없는 프로젝트는 늘 동기화가 아니다.**

동기화 PR 이 아닌 경우의 예(모두 squash 로 병합한다):

| head | 판정 |
|---|---|
| 브랜치 이름만 `sync/upstream-…` 이고 그런 merge 가 없음 | 보통 PR |
| 정식판 태그가 붙지 않은 rc·nightly 커밋을 합침 | 보통 PR |
| `origin/main` 을 합친 merge 만 있음 | 보통 PR |
| 원격 `inc` 가 없는 저장소 | 보통 PR |

### 4.2 언제 판정하나

- **검증.** head 의 검증 기록마다 판정해, commit_messages 항목의 `details.upstream` 에 담는다. 담는 것은 원격·URL, merge-base, 동기화 병합들(병합 커밋, 태그 이름, 태그 커밋), 우리 merge 전부, 뺀 원본 커밋 수다.
  - 네트워크는 2번 조건을 만족하는 merge(후보)가 있고 원격 `inc` 가 있을 때만 쓴다. merge 가 없거나 main 을 합친 merge 만 있는 PR 은 원격을 읽지 않는다. 다만 파트 브랜치를 merge commit 으로 합친 LADO 통합 PR 은 그 merge 들이 후보라, `inc` 가 있는 저장소에서는 원격을 읽는다(동기화로 판정되지는 않는다). 이때 원격을 읽지 못하고 기억한 목록도 없으면, commit_locale 규칙을 끈 프로젝트에서도 commit_messages 가 기다린다.
  - 태그 목록은 원격 URL 마다 10분 기억한다. 통합 승인과 그 dry run 은 기억을 쓰지 않고 새로 읽는다.
  - 원격을 읽지 못하면 같은 URL 로 전에 읽은 목록을 쓰고 경고를 남긴다. 그런 목록도 없으면 commit_messages 가 «검증 중»으로 기다린다. 기다리는 기록은 승인할 수 없다.
  - 읽기에 실패하면 그 뒤 1분 동안은 원격을 다시 읽지 않는다. 닿지 않는 원격이 검증을 거듭 붙잡지 않게 하려는 것이다. 통합 승인과 그 dry run 은 이 1분과 상관없이 다시 읽는다.
- **승인.** 통합 승인은 그 기록의 해시에 서명한다. 그래서 사람이 앱에서 본 판정이 그대로 승인된다.
- **병합.** 병합할 때는 새로 판정하지 않고, 승인한 head 의 저장된 기록을 읽는다. 승인 뒤 대상 브랜치가 움직여 병합 관문이 그 head 의 기록을 다시 계산해 저장했으면 그 기록이다(head 가 같아 판정도 같다). 기록이 없거나 commit_messages 가 기다리는 중이면, 네트워크 없이 git 만으로 후보를 본다. 후보가 없으면 squash 로 병합하고, 있으면 병합을 거절한다(`LADO_MERGE_GATE_FAILED`). 동기화일 수 있는 head 를 squash 하지 않기 위해서다.
- **head 가 바뀌면.** 승인은 head 마다 따로다. 새 head 는 승인이 없어 병합되지 않고, 새 head 의 기록에서 다시 판정된다.
- **리뷰.** AO 리뷰를 띄울 때는 저장된 기록에 기대지 않고 그 자리에서 같은 판정을 돈다(기억한 태그 목록을 쓴다). 첫 리뷰는 LADO 가 그 head 의 기록을 저장하기 전에 돌기 때문이다.

### 4.3 병합 방식

- 동기화 PR 은 merge commit 으로 병합한다: GitHub 는 `merge_method: merge`, GitLab 은 `squash=false`. 다른 PR 은 지금처럼 squash 다.
- LADO 병합 관문(통합 승인, head, 대상 브랜치, base 이동, 순서, DB 작업)과 expected head SHA 검사는 그대로다([TDD.md §7.2](TDD.md#72-ao-merge-route)). 방식은 관문을 모두 지난 뒤에 고른다.
- main 규칙셋의 필수 검사 `lado/integration`·`build-test` 도 그대로다. 규칙셋과 저장소 설정은 이미 merge commit 을 허용한다(2026-12-01 확인).
- GitHub merge commit 의 제목은 기본값 «Merge pull request #N from …»(영어)이다. squash 와 달리 PR 제목이 main 의 커밋 제목이 되지 않는다.

### 4.4 검수 자료 세 가지

동기화 PR 의 전체 diff 에는 원본 변경 수천 개 파일이 들어 있다(v0.15.8 은 7,007개). 그래서 원본 변경은 전체 diff 로 검토하지 않고, 다음 셋을 검토한다.

1. **우리 커밋 전부.** 동기화 병합 앞과 뒤의 커밋이 모두 들어간다. 기록의 `details.commits` 와 같은 집합이다.

   ```bash
   git log -p --no-merges <head> --not <merge-base> <태그 커밋…>
   ```

2. **우리 merge 마다의 충돌 해결.** 동기화 병합과, 뒤에 main 을 다시 합친 merge 가 들어간다. 원본 이력 안의 merge 는 원본 내용이라 빠진다.

   ```bash
   git show --remerge-diff <merge>
   ```

   remerge-diff 는 git 이 자동으로 합친 결과(충돌 표시 포함)와 실제 merge 결과의 차이다. 충돌 표시를 지운 줄도 차이로 나온다.

3. **마지막 동기화 병합 뒤의 결과.**

   ```bash
   git diff <마지막 동기화 병합> <head>
   ```

최종 트리는 «base 와 태그의 자동 병합»에 우리 커밋과 우리 merge 의 충돌 해결을 더한 것이다. 그래서 1과 2가 우리 변경을 빠짐없이 덮는다.

LADO 는 이 세 명령을 실제 SHA 와 함께 두 곳에 보인다.

- AO 네이티브 리뷰어의 작업 글(task.md) 끝에 붙는 메모. 리뷰어는 이 메모대로 원본 변경을 빼고 검토한다. 단 원격 URL 이 공식 원본(`github.com/OrchestratorInc/agent-orchestrator` 의 HTTPS·SSH 주소)이 아니면, 메모는 맨 앞에 경고를 두고 전체 diff 를 검토하라고 한다. LADO 가 URL 을 고정하지 않으므로, URL 을 확인하지 않는 AI 리뷰어에게 원본 변경을 빼라고 하지 않기 위해서다.
- 앱의 검증 절, commit_messages 행 아래의 동기화 줄.

### 4.5 커밋 메시지 검사에서 원본 커밋을 뺀다

commit_messages 항목은 merge-base..head 의 비병합 커밋을 한국어로 판정한다. 동기화 PR 이면 원본의 영어 커밋이 들어와 실패한다(v0.15.8 은 우리 main 에 없는 비병합 커밋이 1,187개다). 그래서 동기화 PR 에서는 원본 커밋을 판정하지도 세지도 않는다.

- 판정하는 것은 우리 커밋(§4.4 의 1번 집합)뿐이다. 동기화 병합 앞과 뒤의 우리 커밋은 모두 판정한다.
- 뺀 원본 커밋 수는 `details.upstream.commits` 에 남는다.
- 프로젝트가 commit_locale 규칙을 꺼서 항목이 `not_required` 여도 `details.upstream` 은 남는다.

### 4.6 변경 크기를 세는 곳

| 곳 | 동기화 PR 에서의 처리 |
|---|---|
| commit_messages 항목 | 원본 커밋을 빼고 판정하고 센다(§4.5) |
| PR 설명 머리말의 변경 수(`.agents/skills/pr-description/SKILL.md`) | 우리 변경(우리 커밋 구간과 충돌 해결)만 센다 |
| paths 항목(계획 밖 경로 수, 보호 경로) | 그대로 전체 diff 를 본다. 동기화 계획은 `**` 와 보호 경로 이름을 적으므로 계획 밖 경로는 0 이다(§9) |
| base_overlap, 추천의 earlier_overlap | 크기가 아니라 경로 겹침이다. 원본 변경도 실제로 겹치므로 그대로 둔다(§4.7) |
| AO PR 파일 패널 | **예외.** 표시 한도(파일 5,000개, 커밋 250개)를 그대로 둔다. 아래 설명 |

LADO 안에는 diff 줄 수에 거는 경고나 한도가 없다.

**AO PR 파일 패널 한도를 예외로 두는 이유.** 이 한도는 원본(AO) 코드의 표시 한도다(`backend/internal/service/session/workspace_files.go` 의 `maxWorkspaceFiles = 5000`, `maxCommitLogCommits = 250`). 경고나 관문이 아니어서 병합을 막지 않는다. 고치면 동기화 때마다 그 파일에서 충돌이 늘어난다. 그래서 그대로 두고, 동기화 PR 의 검토는 §4.4 의 세 명령으로 한다. 첫 동기화(v0.15.8, 약 7,000개 파일)에서는 패널의 파일 목록이 잘린다.

### 4.7 병합 순서: 동기화 PR 은 마지막에 승인한다

base_overlap 은 다른 PR 이 main 에 병합된 뒤, 열린 PR 이 바꾼 경로(또는 계획이 이름으로 댄 경로)와 main 에 새로 들어온 경로가 겹치면 승인을 철회하고 main 을 다시 받게 하는 검사다.

- 동기화 PR 이 병합되면 원본 변경 수천 개 파일이 main 에 들어온다. 그러면 열린 다른 PR 은 거의 모두 base_overlap 으로 main 을 다시 받고 다시 검증받아야 한다.
- 그래서 열린 다른 작업을 먼저 병합하고, 동기화 PR 은 마지막에 승인한다.
- 동기화 PR 이 기다리는 동안 다른 PR 이 병합되면 동기화 PR 이 base_overlap 을 받는다. 그때는 동기화 브랜치에 `git merge origin/main` 으로 main 을 받는다(rebase 하지 않는다). 새 head 가 다시 검증되면 승인한다.
- merge commit 으로 병합된 동기화 PR 자신은 base_overlap 으로 철회되지 않는다. 병합 뒤 head 가 main 의 조상이 되기 때문이다.

## 5. 원본이 새로 더한 워크플로

원본은 `.github/workflows/` 에 이 포크에 없는 워크플로를 더한다. 이 포크는 리눅스에서만 쓴다(#38).

**기본 규칙: 파일은 고치지 않고, GitHub 에서 그 워크플로를 끈다.** 파일을 지우거나 고치면 동기화 때마다 그 파일에서 충돌이 난다.

```bash
gh workflow list --all -R lloydkwon/agent-orchestrator-fork
gh workflow disable <파일 이름> -R lloydkwon/agent-orchestrator-fork   # 예: tau-conformance.yml
```

GitHub 에 그 워크플로가 보여야 끌 수 있다. 끄기 전에 동기화 PR 에서 한 번 돌 수 있다. 새 워크플로는 필수 검사가 아니고, LADO 는 필수 검사가 이름으로 있으면 그것만 세므로 병합을 막지 않는다.

**켜는 조건: 다음 셋을 모두 만족할 때만 켠다.**

1. 리눅스 러너에서만 돈다.
2. 원본 조직의 비밀값·변수가 없어도 돈다.
3. 우리 코드의 회귀를 잡는다.

v0.15.8 에 있고 우리 `main` 에 없던 워크플로 9개는 다음과 같다. `git show refs/remotes/inc/tags/v0.15.8:.github/workflows/<파일>` 로 읽었다. 켤지는 v0.15.8 동기화(#63)에서 정했다. 맨 오른쪽 칸이 그 결정이다.

| 파일 | 트리거 | 러너 | 비밀값·변수 | 하는 일 | 이 포크 |
|---|---|---|---|---|---|
| `ci.yml` | push(`main`), pull_request(opened·synchronize·reopened·ready_for_review·converted_to_draft) | `ubuntu-latest` | 없음(`github.token`) | `scripts/ci-lanes.mjs` 로 바뀐 영역을 골라 `go.yml`·`cli-e2e.yml`·`frontend.yml`·`mobile.yml` 을 재사용 워크플로로 부르고, `ci-ok` 가 결과를 모은다 | 켬. `go` 작업만 `false &&` 로 끈다(§3 의 6단계). 리눅스만 돌고 비밀값이 없고 frontend·cli-e2e·config 회귀를 잡는다 |
| `ci-retarget.yml` | pull_request(edited) | `ubuntu-latest` | 없음(`github.token`, `actions: write`) | PR 의 base 가 `main`·`stable` 로 바뀌면 그 head 의 `ci.yml` 실행을 다시 돌린다 | 끔. PR base 가 바뀔 때 `ci.yml` 을 다시 돌릴 뿐이고, LADO PR 의 base 는 늘 `main` 이다 |
| `cloud-contract-compat.yml` | pull_request(paths: `contracts/cloud/openapi.yaml` 등) | `ubuntu-latest` | 없음 | oasdiff 로 AO Cloud 계약의 깨지는 변경을 막는다(`contract-breaking-change` 라벨이면 통과) | 끔. 우리 코드는 `contracts/cloud/` 를 바꾸지 않는다 |
| `contributor-project.yml` | workflow_dispatch, schedule(15분마다), pull_request(paths: `.github/scripts/contributor-project/**` 등) | `ubuntu-latest` | `secrets.AO_CONTRIBUTOR_APP_PRIVATE_KEY`, `vars.AO_CONTRIBUTOR_PROJECT_URL` | 원본의 기여자 GitHub Project 를 맞춘다. `owners`·`sync` 작업은 `github.repository == 'OrchestratorInc/agent-orchestrator'` 일 때만 돌고, PR 에서는 스크립트 시험만 돈다 | 끔. 원본 조직의 비밀값·변수가 필요하고 15분마다 예약 실행된다 |
| `harness-proof-build.yml` | workflow_dispatch | `ubuntu-latest` | 없음 | 손으로 부를 때 리눅스 데몬을 빌드해 artifact 로 올린다 | 끔. 손으로만 부르는 빌드이고 회귀를 잡지 않는다 |
| `linux-arm64-host.yml` | workflow_call(`build-artifacts.yml` 이 부름), pull_request(paths: `backend/**` 등) | `ubuntu-22.04-arm` | `vars.VITE_WORKOS_CLIENT_ID`(릴리스 빌드에서만 필수) | arm64 리눅스 호스트 패키지(데몬, Node ACP 런타임, tmux)를 빌드한다 | 끔. arm64 패키지를 배포하지 않는다. 우리 코드의 빌드는 `go.yml` 이 본다 |
| `open-interpreter-conformance.yml` | pull_request(paths: `backend/internal/adapters/agent/openinterpreter/**`, `backend/internal/cli/hooks*.go` 등), workflow_dispatch | `ubuntu-latest` | 없음 | 배포된 Open Interpreter 바이너리로 어댑터를 시험한다 | 끔. `cli/hooks*.go` 변경에도 돌지만 openinterpreter 어댑터만 시험해 LADO 훅을 검사하지 않고, 바깥 바이너리를 내려받는다 |
| `public-boundary.yml` | push(`main`), pull_request | `ubuntu-latest` | 없음 | `scripts/check-public-boundary.sh` 로 비공개 경로·import 가 들어오지 않았는지 본다 | 켬. 리눅스, 비밀값 없음. `cloud/` 가 다시 추적되거나 비공개 모듈을 부르면 잡는다 |
| `tau-conformance.yml` | pull_request(paths: `backend/internal/adapters/agent/tau/**` 등), workflow_dispatch | `ubuntu-latest` | 없음 | 해시를 고정한 Tau 휠로 어댑터를 시험한다 | 끔. tau 어댑터만 보고 우리 코드가 닿지 않는다 |

v0.16.2 에서 하나가 더해졌다.

| 파일 | 트리거 | 러너 | 비밀값·변수 | 하는 일 | 이 포크 |
|---|---|---|---|---|---|
| `host-packages.yml` | workflow_call(`build-artifacts.yml` 이 부름), pull_request(paths: `frontend/acp-runtime/**`, `scripts/install.sh` 등) | macOS(arm64·x64)와 `ubuntu` | 없음 | 데스크톱 앱 없이 쓰는 호스트 패키지(데몬, chat host, Node ACP 런타임, tmux)를 빌드한다 | 끔(2026-12-24). macOS 러너를 쓰고, 이 포크는 호스트 패키지를 배포하지 않는다. 파일은 그대로 둔다(`frontend/release-workflows.test.ts` 가 읽는다) |

v0.16.3 에서 셋이 더해졌다(#114).

| 파일 | 트리거 | 러너 | 비밀값·변수 | 하는 일 | 이 포크 |
|---|---|---|---|---|---|
| `ci-main-broken.yml` | workflow_run(`CI` 가 `main` 에서 끝남) | `ubuntu-latest` | `secrets.CI_FIX_HOOK_URL`, `secrets.CI_FIX_HOOK_SECRET` | `main` 의 CI 가 실패하면 원본의 «CI 고치기» 자동화를 부른다. 작업 조건이 `github.repository == 'OrchestratorInc/agent-orchestrator'` 라 이 포크에서는 늘 건너뛴다 | 끔. 원본 저장소 조건과 원본 비밀값이 있어야 하고, 건너뛴 실행만 쌓인다 |
| `launch-benchmark.yml` | workflow_dispatch | macOS·Windows·`ubuntu-24.04` 행렬 | `vars.VITE_WORKOS_CLIENT_ID` | 두 ref 의 앱을 패키징해 OS 마다 켜지는 시간을 잰다 | 끔. macOS·Windows 러너를 쓰고, 손으로만 부르며 회귀를 잡지 않는다 |
| `security-audit.yml` | pull_request·push(`main`)(paths: `backend/go.mod`·`go.sum`, `**/package.json`·`package-lock.json` 등), schedule(월요일 06:17 UTC), workflow_dispatch | `ubuntu-latest` | 없음 | `govulncheck` 로 배포하는 Go 바이너리를, `scripts/audit-shipped-deps.mjs` 로 배포하는 npm 의존성을 알려진 취약점에 대 본다. `ci-ok` 에 들지 않아 병합을 막지 않는다 | 켬. 리눅스만 돌고 비밀값이 없고, 이 포크가 더한 의존성(`go-webauthn` 등)의 권고도 잡는다. 주간 실행이 실패하면 알림이 온다 |

`security-audit.yml` 이 PR 에서 실패하면 권고가 가리키는 패키지만 lockfile 에서 올린다. 그보다 큰 수정이 필요하면 고치지 않고 PR 설명에 적는다. 원본이 `.github/` 에 더한 Dependabot 설정(`dependabot.yml`)은 받지 않는다(v0.16.3 동기화에서 지움): 의존성은 원본 동기화로 올라오고, 이 포크에 열리는 자동 PR 은 LADO 흐름 밖의 일이 된다. 지우기 전에 `git grep -n 'dependabot\.yml' -- scripts .github frontend/scripts` 로 그 파일을 읽는 시험이 없는지 본다.

권고를 고친 판이 이 기계의 npm 설정 `min-release-age`(7일)보다 새것이면 npm 이 그 판을 고르지 않는다. `npm update <패키지> --package-lock-only` 와 `npm audit fix --package-lock-only` 가 바꾼 것 없이 끝난다. 이 설정은 공급망 보호 장치이므로 우회하거나 lockfile 을 손으로 고치지 않는다. PR 설명에 권고와 고친 판의 날짜를 적고, 날짜가 지난 뒤 따로 올린다. v0.16.3 동기화(2026-12-30)에서 `frontend/acp-runtime` 의 `node-forge` 1.4.5 가 그랬다. 권고는 12-27 부터 나왔고 고친 판은 1.5.0(12-27)·1.6.0(12-28)이다. 원본 `main` 은 그 뒤 `@anthropic-ai/sandbox-runtime` 의존을 걷어 내 풀었고, 그것은 다음 동기화로 온다.

`harness-release-feeds.yml`(검사 이름 `live-feeds`)은 원본의 하네스 목록이 읽는 바깥 릴리스 피드를 실제로 부른다. `backend/internal/service/systeminstall/` 의 몇 파일이 바뀐 PR 에서 돌고, 포크에서는 예약 실행을 건너뛴다. 우리 코드의 회귀를 잡는 검사가 아니고 필수 검사도 아니다. v0.16.3 동기화 PR 에서는 목록의 저장소 하나가 404 를 내 실패했다. 실패하면 로그에서 어느 피드인지만 확인한다.

v0.15.8 의 9개는 모두 리눅스 러너다(`linux-arm64-host.yml` 만 arm64). 기존 워크플로 네 개가 재사용 워크플로로 바뀐 것과 그 파일의 포크 수정은 §3 의 6단계를 본다. «끔» 으로 정한 7개는 파일을 고치지 않고, 동기화 PR 에서 한 번 돌아 GitHub 에 보이면 위 `gh workflow disable` 로 끈다. 보이지 않으면 PR 설명의 «병합 뒤 할 일» 에 명령을 적는다.

## 6. 급한 수정

정식판 사이에 원본의 급한 수정이 필요하면 그 커밋만 받는다. 이것은 동기화 PR 이 아니라 보통 LADO 작업이다.

```bash
git cherry-pick -x <원본 커밋>
git commit --amend -m "fix: <한국어 제목>" -m "(cherry picked from commit <원본 커밋 전체 SHA>)"
```

- 보통 PR 이므로 커밋 메시지 검사가 이 커밋도 판정한다. 그래서 제목을 한국어로 고치고, `-x` 가 붙인 `(cherry picked from commit …)` 줄은 남긴다.
- 보통 PR 은 squash 로 병합된다. 커밋 본문이 main 에 남는다고 기대하지 말고, PR 설명에 원본 커밋 SHA 와 원본 PR 링크를 적는다.
- 나중에 그 수정이 든 정식판을 합칠 때 같은 변경이 한 번 더 들어온다. 내용이 같으면 대개 깨끗이 합쳐지지만, 우리가 그 뒤에 그 줄을 고쳤다면 충돌이 난다. 아래 표의 «들어간 정식판»을 보고 그 동기화에서 확인한다.
- 원본도 `main` 의 수정을 정식판에 `cherry-pick -x` 로 넣는다(PR #9251). 그래서 원본 `main` 의 커밋은 정식판의 조상이 아닐 수 있다. 들어간 정식판은 `git log --oneline --grep='cherry picked from commit <원본 커밋>' refs/remotes/inc/tags/<태그>` 나 릴리스 노트로 찾는다.

받은 급한 수정:

| 날짜 | 원본 커밋·PR | 이유 | 우리 PR | 들어간 정식판 |
|---|---|---|---|---|
| 2026-12-24 | `5d9f2e5d0`, 원본 PR 11883 가운데 `mergePermissionToolCall` 과 그 호출·시험 | v0.16.2 가 올린 `claude-agent-acp` 0.118.0 은 권한 요청에 `kind` 를 싣지 않는다. 리뷰어 판정은 실행 명령(`execute`)만 허용하므로, 채팅으로 도는 AO 리뷰어가 리뷰를 하나도 제출하지 못했다. 앞서 온 `tool_call` 에서 빠진 값을 채운다. 나머지(`noFileEdits` 의 판정)는 v0.16.2 에 없는 코드라 옮기지 않았다 | #109(v0.16.2 동기화에 함께 넣음) | v0.16.3. 동기화(#114)에서 `acp/client.go` 의 충돌을 원본 판으로 풀었다. 포크가 미리 넣은 판은 남지 않았다 |

## 7. LADO 코드의 자리

- LADO 코드는 `lado` 로 시작하는 파일·패키지에 둔다. 자리는 [TDD.md §1.1](TDD.md#11-where-new-code-goes) 표다.
- LADO 마이그레이션은 `backend/internal/storage/sqlite/migrations_lado/` 에만 둔다(지금 `0001`~`0032`). 원본 마이그레이션 폴더 `backend/internal/storage/sqlite/migrations/` 에는 우리 파일을 넣지 않는다. 원본은 v0.15.8 에서 이 폴더의 새 파일 이름을 시각 꼴(`20261126154409684_session_role_agent.sql`)로 쓰고 있어, 우리 번호를 넣으면 동기화 때 순서와 이름이 꼬인다.
- 원본 파일을 고칠 때는 LADO 코드를 부르는 몇 줄의 훅만 넣고, [TDD.md §1.2](TDD.md#12-hook-lines-in-shared-files) 표에 적는다. 동기화의 충돌은 대개 이 줄에서 나므로, 표를 보며 이 줄을 지킨다.
- 두 트랙이 같은 원본 표를 고치면 부딪힌다. v0.16.2 에서 LADO 0027 과 원본 마이그레이션이 `reports.project_id` 를 서로 다르게 고쳐, 그대로 두면 새 DB 도 기존 DB 도 열리지 않았다. 이미 병합된 마이그레이션은 어느 쪽도 고치지 않으므로 원본 트랙 앞뒤의 도우미로 맞췄다([TDD.md §4.1](TDD.md#41-separate-migration-track)). 새 LADO 마이그레이션은 원본 표를 고치지 않는다.
- 원본 파일 안에서 원본과 다르게 둔 판정: 리뷰어 권한 판정 `backend/internal/adapters/agent/claudecode/reviewer_policy.go` 는 `ao review submit --session <워커> --reviews -` 를 파이프·heredoc 으로 허용한다(#104). 포크의 GitLab 리뷰 지시문(`review/prompt.go` 의 `gitLabReviewTexts`)이 줄 단위 지적을 이 JSON 으로만 실을 수 있어서다. 원본(v0.16.2 까지)은 이 꼴을 막고, 원본 시험 `cli/hooks_test.go` 의 `"ao review submit pipe"`·`"batch heredoc"` 기대값이 `"deny"` 다. 동기화에서 이 파일이 충돌하면 원본 판을 받은 뒤 `--reviews -` 갈래(`reviewerSubmitBatchArgs`)만 다시 얹고, 원본 `hooks_test.go` 의 그 두 기대값만 `"allow"` 로 되돌린다. 그 뒤 `review/prompt_gitlab_test.go` 의 `TestGitLabSubmitCommandsPassTheReviewerPolicy` 와 `TestReviewerSubmitCommandAllowed`, `TestHooks_ReviewerPermissionRequestAnswersInsteadOfBlocking` 이 통과하는지 본다. 고친 원본 시험 파일과 줄 수는 [TDD.md §1.2](TDD.md#12-hook-lines-in-shared-files) 표의 `reviewer_policy.go` 행에 있다.
- 병합 준비 판정(#115)은 규칙·읽기·알림이 모두 LADO 파일에 있고 원본 파일에는 훅만 있다. 본체는 `domain/lado_merge_verdict.go`(규칙), `service/ladomergeverdict/`(읽기), `service/ladoverify/mergeorder.go`(앞선 작업과의 겹침), `service/session/lado_merge_verdict.go`(세션 낮추기), `lifecycle/lado_merge_verdict.go`(알림), `daemon/lado_merge_verdict_wiring.go`(배선)다. 설계는 [TDD.md §3.2](TDD.md#32-derived-state)와 [§3.3](TDD.md#33-board-placement) 에 있다. 이 훅들은 빠져도 빌드가 되고, 병합할 수 없는 LADO 세션이 다시 «Mergeable» 로 보이거나 `ready_to_merge` 알림을 받는다. 동기화에서 아래 파일이 충돌하면 원본 판을 받은 뒤 `LADO fork (#115)` 표식이 붙은 줄을 다시 얹고 옆의 시험을 돌린다.

  | 원본 파일 | 훅 | 빠지면 | 고정하는 시험 |
  |---|---|---|---|
  | `backend/internal/daemon/daemon.go` | `wireLadoMergeVerdicts(...)` 호출, CDC 구독(`ladoMergeNotices.Observe`), `Start`, 종료 때 구독 해제와 대기 다섯 줄 | 판정이 세션 서비스와 lifecycle 에 꽂히지 않아 표시도 알림도 PR 사실만 따른다. LADO 사실이 바뀌어도 다시 판정하지 않는다 | `daemon` 의 `TestDaemonKeepsLadoMergeVerdictWiring`(줄이 있는지), `TestLadoMergeVerdictShowsOnSessionsByMergeState`·`TestLadoMergeVerdictHoldsBehindAnEarlierTask`(실제 배선, GitHub·GitLab) |
  | `backend/internal/lifecycle/reactions.go` | `ApplySCMObservation` 의 `m.ladoMerge.mu` 잠금 두 줄과 `ready = m.ladoMergeAllows(ctx, id, ready)` 한 줄 | `ready_to_merge` 알림이 LADO 판정 없이 PR 사실만 따른다. 잠금은 판정을 읽는 일과 알림을 내는 일을 한 묶음으로 만들어 SCM 관측과 LADO 이벤트의 재판정이 엇갈리지 않게 한다 | `lifecycle` 의 `TestReadyToMergeFollowsLadoVerdict`, `TestReadyToMergeOnLadoVerdictReadError` |
  | `backend/internal/lifecycle/manager.go` | `Manager` 의 `ladoMerge ladoMergeState` 칸 | 빌드가 깨진다(위 훅이 읽는다) | 컴파일러 |
  | `backend/internal/service/session/service.go` | `ladoMergeVerdicts` 칸, `sessionsFromRecords`·`toSession` 의 `ladoMergeVerdictsOf` 한 번 읽기, `toSessionWithLadoMerge`, `buildSession` 의 `ladoMergeHeld` | 세션 응답이 낮아지지 않고 `ladoMerge` 칸이 비어 화면이 이유를 못 보인다 | `session` 의 `TestListLowersMergeableLadoSessionsThatAreNotReady`, `sqlite` 의 `TestLadoMergeVerdictReadsAreBatched`(세션 수와 무관한 왕복 수) |
  | `backend/internal/domain/session.go`, `httpd/apispec/specgen/lado_operations.go` | `Session.LadoMerge` 와 `displayStatus` 의 `Merge on hold`, 스키마 이름 `LadoMergeVerdict` | 응답에 칸이 없거나 `npm run api` 의 결과가 달라진다 | `httpd` 의 spec drift 시험, CI 의 `codegen-drift` |
  | `packages/product-ui/src/session-models.ts`, `session-presentation.ts` | `DISPLAY_STATUSES` 의 `Merge on hold` 와 번역 키 `displayStatus.mergeOnHold` | 상태 자리에 영어 원문이 그대로 나오거나 타입 검사가 깨진다 | `npm run product-ui:check` |
  | `frontend/src/renderer/lib/pr-display.ts`, `session-pr-line.ts`, `components/PRPills.tsx` 와 이들을 부르는 화면 | 선택 인자 `ladoHold`(`prCardPresentation`, `prQuickStatus`, `sessionPRLine`, `prStatusDot`) | 세션은 보류인데 PR 줄·알약·병합 줄이 «병합 준비»를 말한다 | `pr-display.test.ts`, `session-pr-line.test.ts`, `PRPills.test.tsx`, `SidebarV2.test.tsx`, `SessionsBoard.test.tsx` |
  | `frontend/src/renderer/lib/event-transport.ts` | `ladoEventMovesSessionList(payload)` 한 줄 | LADO 실행이나 DB 변경이 바뀌어도 세션 목록을 다시 읽지 않아, 다른 세션 이벤트가 올 때까지 옛 표시가 남는다 | `event-transport.test.ts` |

  원본이 `DeriveKanbanPresentation` 의 열이나 표시 문구를 바꾸면 `ladoMergeHeld` 가 낮추는 대상을 맞춘다: 상태 `mergeable`·`approved` 는 `pr_open` 으로, 열 `ready` 는 `validating` 으로, 표시 `Mergeable`·`Approved` 는 `Merge on hold` 로 낮춘다. 원본이 «병합 가능»을 뜻하는 새 값을 더하면 세 함수(`status`, `column`, `display`)에 더한다. 원본이 세션 목록을 만드는 새 경로를 더하면 그 경로도 `ladoMergeVerdictsOf` 를 목록마다 한 번만 부르는지 본다. 세션마다 부르면 DB 왕복이 세션 수만큼 늘어난다.

## 8. LJY981008 포크에서 옮겨 오기

원격 `upstream` 은 `LJY981008/agent-orchestrator-fork` 다(push 막힘). 이 포크도 LADO 를 만든다.

- 그쪽을 merge 로 받지 않고, 필요한 PR 만 골라 `git cherry-pick -x` 로 옮긴다. 두 포크의 LADO 는 갈라진 지 오래라 번호와 구조가 다르다. 그쪽도 2026-12 부터 원본을 합치므로(v0.16.2 뒤 그쪽 `main` 과의 merge-base 는 원본 커밋 `95c23fa32`), 우리가 아직 받지 않은 원본 코드 위에서 만든 부분이 섞여 있는지 본다.
- 마이그레이션·ADR 번호는 우리 다음 번호로 다시 매긴다. 2026-12-01 에 다음이 겹쳤다.

  | 그쪽 | 우리 |
  |---|---|
  | `migrations_lado/0021_lado_stage_agents.sql`(main) | `migrations_lado/0021_lado_issue_plans.sql` |
  | 채팅 기록 보관 기간 마이그레이션 `0022`(그쪽 PR #112) | `migrations_lado/0022_lado_run_directly.sql`. #93 이 그쪽 것을 `migrations_lado/0031_lado_chat_retention.sql` 로 옮겼다 |
  | 채팅 기록 보관 기간 ADR `0014`(그쪽 PR #112) | `docs/LJY-PRD/adr/0014-phone-passkey-approvals.md`. #93 이 그쪽 것을 `docs/LJY-PRD/adr/0016-chat-retention.md` 로 옮겼다 |
  | 무거운 실행 차례 마이그레이션 `0048_lado_heavy_runs.sql` 과 ADR `0032`(그쪽 PR 266) | #118 이 `migrations_lado/0032_lado_heavy_runs.sql` 과 `docs/LJY-PRD/adr/0018-lado-heavy-runs.md` 로 옮겼다. 우리 마이그레이션 번호 0032 는 그쪽 ADR 번호 0032 와 우연히 같을 뿐이다 |

- 번호를 바꿀 때는 파일 이름과 함께 그 번호를 가리키는 시험·문서(TDD 등)도 고친다.
- 옮긴 PR 의 설명에 그쪽 PR 링크와 커밋 SHA 를 적는다.
- 그쪽도 2026-12 부터 원본 정식판을 받는다. 같은 태그를 먼저 받았으면 그쪽의 동기화 PR 이 «원본이 무엇을 깨는가»의 좋은 목록이 된다. v0.16.2 는 그쪽 PR 226 을 참고했고, 네 가지를 옮겼다: 긴 리뷰 묶음 폴더 숨기기(`attachmentstore/lado_ignore.go`), SSH 포트가 다른 원격 비교(`domain/lado_remote_host.go`), 원본 묶음 위의 리뷰 댓글 규칙(`lifecycle/lado_review_feedback.go`), `ao doctor` 의 GitLab 토큰 확인(`cli/lado_doctor_gitlab.go`). 그쪽의 LADO 기능은 옮기지 않았다.
- 옮긴 기록: 2026-12-07 #93 이 그쪽 PR #112(채팅 기록 보관 기간, 커밋 `a9d71ede2`)를 옮겼다. 충돌은 22파일이었고, 그쪽이 원본을 합치지 않아 옛 원본 채팅 코드 위에서 만든 부분(활동 행, 타임라인 접기)은 이 포크의 원본 동기화 뒤 구조로 다시 얹었다.
- 옮긴 기록: 2026-12-31 #115 가 그쪽 PR 274(병합 준비 판정, 커밋 `d1c27f656`)와 PR 279(병합 상태를 못 읽으면 검증 중으로 보이고 세션 없는 DB 변경 이벤트도 전체를 다시 판정한다, 커밋 `9e767a56c`)를 옮겼다. `git cherry-pick -x` 한 번으로 옮기지 않고 파트 여덟으로 나눠 파트마다 파일과 패치를 가져왔다. 66파일을 한 워커가 옮기면 맥락 요약이 거듭되어서다. 출처는 커밋 본문의 한 줄과 이 줄, PR 본문의 링크로 남겼다. 그쪽과 다르게 한 것은 셋이다. (1) 이 포크의 병합 방식([adr/0015](adr/0015-merge-on-integration-approval.md))에 맞춰 판정 표를 다시 썼다: 사람의 차례인 `integration_pending` 과 `merge_waiting` 만 준비됨이고, LADO 가 스스로 병합하는 중이거나 병합이 멈춘 실행은 그 이유로 보류다. 그쪽이 준비됨으로 두는 병합 상태 `db_change`·`merged` 도 보류다. (2) 그쪽에 없는 병합 순서 권고와 맞추려고 `earlier_overlap` 보류를 더했다(`ladoverify.EarlierOverlaps`, 권고와 같은 함수로 고르고 맞댄다). (3) `Merge on hold` 를 번역 표에 넣고 채팅의 워커 줄에도 보류를 보였으며, 모바일은 보류인 PR 의 권유 머리말이 «Mergeable» 로 남던 것을 고쳤다.
- 옮긴 기록: 2026-12-31 #116 이 그쪽 PR 244(세션 목록에서 끝난 세션의 본문 빼기, 계속 없는 사용량 원본의 재시도 멈추기, 앱 쪽 `daemon.log` 상한, 커밋 `e1c4aaf0e`)를 `git cherry-pick -x` 로 옮겼다. 충돌은 10파일이었다(원본 v0.16.3 을 받은 뒤라 겹친 곳이 많았다). 원본 파일은 이 포크 쪽을 받고 훅만 다시 얹었다. 넣지 않은 것은 셋이다. (1) 그쪽의 `ListLiveSessions` 쿼리와 store 메서드: 원본 v0.16.3 에 같은 이름이 이미 있어, 넣으면 sqlc 와 컴파일이 실패한다. (2) live 어댑터(`daemon/lado_live_sessions.go`)와 그 시험, 주기 루프 여섯의 배선: 다섯 곳은 원본이 이미 `ListLiveSessions` 를 직접 불러 어댑터가 쓰이지 않는 코드가 되고 원본 파일에 훅만 는다. 여섯째인 LADO 알림은 LADO 파일(`daemon/lado_plans_wiring.go`)이 `ListLiveSessions` 를 읽어 프로젝트로 거르게 바꿨다. (3) 그쪽 문서 `upstream-sync.md`: 이 포크에 없는 파일이라 내용을 [TDD.md §1.2](TDD.md#12-hook-lines-in-shared-files)·§5.10·§5.11 과 이 줄에 적었다. 그쪽과 다르게 한 것은 다섯이다. (1) 목록이 비운 본문의 되쓰기 보호를 `recordToUpdate` 로 세션 행을 쓰는 자리 전부로 넓히고(`CommitProviderSwitch`, `UpdateSessionWithLaunchOptions`), 새 자리가 생기면 실패하는 소스 검사 시험을 뒀다. (2) 프로젝트 대화에 보일 글이 없는 끝난 채팅 오케스트레이터는 목록의 `latestMessage` 를 채우지 않는다. 그쪽은 채워서 목록과 단건 조회가 달랐다. (3) `newDaemonLogger` 의 두 줄 훅을 직접 지나는 시험을 더했다. 그쪽 시험 다섯은 훅이 빠져도 통과했다. (4) 포기 로그는 이 포크의 `logIngestion`(#28) 위에 얹었다. (5) 주석의 번호는 `LADO fork (#116, LJY 224)` 로 바꾸고, 유지 모드 데몬의 stderr 에 기본 slog 로거의 줄도 남는다는 것을 주석과 bug-triage 스킬에 적었다(실측은 TDD §5.11).
- 옮긴 기록: 2026-12-31 #117 이 그쪽 PR 254(끝난 LADO 워커가 남긴 프로세스 정리, 커밋 `31242ac89`)를 옮겼다. `git cherry-pick -x` 로 옮기지 않고 파트 넷(표식, 정리 본체, 데몬 배선, 문서)으로 나눠 파트마다 그 커밋에서 자기 파일을 꺼냈다. 새 파일 18개는 `git checkout 31242ac89 -- <경로>` 로 그대로 받고, 원래 있던 파일 여덟 개의 훅은 `git show 31242ac89 -- <파일>` 을 보고 손으로 넣었다. 커밋 하나를 통째로 옮기면 워커 한 명이 21개 경로를 한 맥락에서 다뤄야 해서다. 출처는 `-x` 줄 대신 파트 커밋의 본문과 이 줄, PR 본문의 링크와 SHA 로 남겼다. 이렇게 받으면 충돌 풀이가 없고, 옮겨 온 파일이 그쪽과 같은지를 `git diff --stat 31242ac89 HEAD -- <새 파일>` 한 번으로 잴 수 있다. 이 포크 구조로 다시 얹은 것은 소유 표식(`AO_LADO_OWNER`)을 넣는 자리다. 그쪽은 `applyLadoWorkerEnv` 안에서 넣는다. 이 포크는 Codex 갈래가 그 함수를 지나지 않고 Claude Code 갈래도 LADO 소스가 하나도 없으면 일찍 돌아가서, 그대로 두면 Codex 실행 워커와 «키만 있는 데몬» 의 워커가 표식 없이 시작한다. 그래서 새 함수 `applyLadoOwnerMark` 를 `applyLadoSetupHome` 맨 위(`env == nil` 검사 바로 뒤)에서 모든 에이전트에 대해 한 번 부른다. 그 밖에 그쪽과 다르게 한 것은 셋이다. (1) 옮겨 온 새 파일의 주석은 그쪽 이슈 번호(249)를 그대로 두고, 원래 있던 파일의 훅 주석만 `LADO fork #117` 로 적었다. (2) `daemon.go` 의 훅 넷과 그 순서를 글로 읽는 시험 `TestLadoReapHooksStayInDaemonRun` 을 더했다. 그쪽 배선 시험은 `wireLadoReap` 을 직접 불러서, `Run` 안의 호출이 빠지거나 뒤로 밀려도 통과한다. (3) 그쪽 문서 `upstream-sync.md` 는 이 포크에 없는 파일이라 내용을 [TDD.md §1.2](TDD.md#12-hook-lines-in-shared-files)·[§5.12](TDD.md#512-leftover-processes-of-finished-workers-117) 와 이 줄에 적었다. 그쪽 전용 이름(`LadoRoutineEnv`, `ladoBrowserSettings`, `applyLadoCodexSetup` 같은 것)은 그쪽 diff 의 문맥에 보여도 들이지 않았다.
- 옮긴 기록: 2026-12-31 #118 이 그쪽 PR 266(무거운 실행 차례와 워커 CPU 상한, 커밋 `25105b1cc`), PR 273(스크립트를 내용으로 판정, 워커 전용 Gradle 데몬, 커밋 `4ec8e43ba`), PR 281(차례 시험의 흔들림 고침, 커밋 `1b20a2e8a`)에서 «차례로 돌리기» 만 옮겼다. `git cherry-pick -x` 는 쓰지 않았다. PR 266 은 104파일짜리 한 커밋에 넣지 않는 기능(워커 CPU 상한, 우선순위, 늘 하는 명령 자동 허용)이 섞여 있고 충돌이 12파일이라, 통째로 집어 온 뒤 덜어내는 쪽이 더 위험했다. 새 파일은 셋을 모두 담은 `1b20a2e8a` 에서 `git show 1b20a2e8a:<경로>` 로 받고, 원래 있던 파일에는 해당 줄만 손으로 넣었다. 파트 여덟과 통합으로 나눴고, 출처는 파트 커밋의 본문과 이 줄, PR 본문의 링크와 SHA 로 남겼다. 옮기지 않은 것은 워커 CPU 상한(`worker_cpu_limit`, `AO_LADO_CPU_LIMIT`), `ladopriority`(그쪽 PR 259), `ladoroutine`(그쪽 PR 215), 워커 전용 Gradle 데몬과 그 정리, 이슈·자동화 가드, `Board.Active` 와 감시의 `heavySeen`, `ladotask.RunPlans` 다. 그쪽과 다르게 한 것은 일곱이다. (1) 시험 러너의 `--shard` 만 준 실행도 무겁게 본다. (2) 끄면 지시문의 절 전체가 빠진다. (3) 감싼 실행은 `run_in_background: true` 와 7200000 이상의 `timeout` 이 둘 다 있어야 통과한다. (4) 감시는 기다린 시간만 빼고, 차례를 쥔 시간은 센다. (5) 계획의 test_commands 는 고정된 계획에서 읽고, 배선은 `lado_wiring.go` 와 `lado_watch_wiring.go` 에 둬 원본 `daemon.go` 를 고치지 않는다. (6) Codex 워커는 표시를 받지 않는다. (7) CPU 상한의 문장·칸·표시가 없다. 옮기다가 고친 것이 하나 있다. 계획의 test_commands 에 셸 반복문이 있으면 그쪽 가드는 `done` 을 계획의 명령으로 읽어 워커의 모든 반복문을 거절한다. 여기서는 `ladoShellControlWords` 가 그런 낱말을 뺀다. 원본 파일에 남은 훅은 `session_manager/manager.go` 의 칸 한 줄과 로캘 키 넷이다([TDD.md §1.2](TDD.md#12-hook-lines-in-shared-files)). 설계는 [TDD.md §5.13](TDD.md#513-heavy-run-turns-118), 결정과 측정값은 [adr/0018](adr/0018-lado-heavy-runs.md) 에 있다. 그쪽의 새 커밋을 더 받을 때는 `git diff 1b20a2e8a <새 커밋> -- backend/internal/ladoheavy backend/internal/cli/lado_heavy*` 로 바뀐 곳만 본다.

## 9. 보호 경로

LADO 의 보호 경로는 `.github/**`, `.gitlab-ci.yml`, `.gitlab/**`, `**/CLAUDE.md`, `**/AGENTS.md`, `.claude/**`, `.codex/**`, `.mcp.json`, `.ao/**` 다. 원본도 `AGENTS.md`·`CLAUDE.md`·`.github/**` 를 고친다(v0.15.8 은 `.github/` 아래 파일 45개, `AGENTS.md`, `CLAUDE.md`). 그래서 동기화 작업의 계획은 바뀌는 보호 경로를 `affected_paths` 에 이름으로 적어야 한다. 그렇지 않으면 동기화 PR 의 paths 항목이 `protected_path` 로 실패한다.

- `affected_paths` 의 `**` 로는 보호 경로를 대지 못한다. 보호 glob 마다 그 glob 을 이름으로 대는 항목이 있어야 한다(규칙: `backend/internal/service/ladoverify/paths.go` 의 `protectedPathNamed`).
  - `.github/**` 는 `.github/**` 나 `.github/workflows/*` 처럼 앞 고정 부분이 같은 항목이 댄다.
  - `**/AGENTS.md` 는 `AGENTS.md` 나 `**/AGENTS.md` 가 댄다.
- 원본이 바꾸는 보호 경로는 합치기 전에 이렇게 뽑는다.

  ```bash
  git diff --name-only origin/main...refs/remotes/inc/tags/<태그> -- \
    .github .gitlab .gitlab-ci.yml .claude .codex .mcp.json .ao \
    ':(glob)**/AGENTS.md' ':(glob)**/CLAUDE.md'
  ```

- 동기화 계획의 `affected_paths` 예(v0.15.8):

  ```yaml
  affected_paths:
    - '**'
    - '.github/**'
    - AGENTS.md
    - CLAUDE.md
  ```

## 10. DB 백업

원본 마이그레이션은 되돌릴 수 없다. 동기화가 든 빌드가 한 번 뜨면 DB 가 새 스키마로 바뀐다. 그래서 동기화가 든 빌드를 이 기계에 설치하기 전에 DB 를 백업한다.

- DB 파일은 `<데이터 폴더>/ao.db` 다. 데이터 폴더는 `AO_DATA_DIR` 이 있으면 그것, 없으면 `~/.ao/data` 다(`backend/internal/config/config.go` 의 `resolveDataDir`, `backend/internal/storage/sqlite/db.go` 의 `databaseURI`).
- DB 는 WAL 모드라 옆에 `ao.db-wal`·`ao.db-shm` 이 있다. 데몬이 떠 있을 때 `ao.db` 만 `cp` 하면 WAL 에만 있는 쓰기가 빠진다. SQLite 의 backup API 로 뜬다. 이 기계에는 `sqlite3` 명령이 없어서 Python 으로 한다.

  ```bash
  DB=~/.ao/data/ao.db BAK=~/.ao/data/ao.db.bak-$(date +%Y%m%d)-upstream-<태그> python3 -I -c '
  import os, sqlite3
  db, bak = os.environ["DB"], os.environ["BAK"]
  if os.path.exists(bak): raise SystemExit(f"이미 있다: {bak}")
  src = sqlite3.connect(f"file:{db}?mode=ro", uri=True, timeout=30)
  dst = sqlite3.connect(bak)
  src.backup(dst)
  print(bak, dst.execute("pragma integrity_check").fetchone()[0])
  dst.close(); src.close()'
  ```

  마지막 줄에 `ok` 가 나와야 한다.
- 설치본 자동 업데이트(`lado-autoupdate`, 저장소 밖 도구)도 교체 전에 `ao.db.bak-auto-<시각>` 을 만들지만, 최근 3개만 남기고 지운다. 동기화 설치의 백업은 위처럼 이름을 붙여 따로 남긴다. 손으로 설치본을 바꿀 때의 순서는 `AGENTS.md` 의 «이 기계의 설치본 바꾸기 (LADO fork)» 절을 따른다.
- v0.16.2 가 든 빌드가 처음 뜰 때는 원본 마이그레이션 61개가 돈다. 이 기계의 508MB DB 사본에서는 `Open` 이 2.0초 걸렸고 디스크는 6MB 더 썼다([TDD.md §4.1](TDD.md#41-separate-migration-track)). LJY981008 포크는 큰 DB 에서 7분 44초와 DB 크기만큼의 여유 공간이 들었다고 적었다. 설치 전에 여유 공간이 DB 크기의 두 배(백업 하나 포함) 이상인지 본다.
- v0.16.3 이 든 빌드가 처음 뜰 때는 원본 마이그레이션 35개가 돈다. 이 기계의 963MB DB 사본에서는 `Open` 이 1.2초 걸렸고 `ao.db` 는 2MB 늘었다. 이 판부터는 원본이 마이그레이션 전에 DB 전체를 `<데이터 폴더>/backups/ao-before-update.db` 로 한 번 더 뜬다(`storage/sqlite/database_copy.go` 의 `copyBeforeArtifactVersionsMove`, 사본에서 0.7초·963MB). 이 사본을 쓸 자리가 없으면 아무것도 바꾸지 않고 시작을 멈춘다. 그래서 여유 공간은 DB 크기의 두 배(이름 붙인 백업 하나와 원본의 사본 하나) 이상이어야 한다. 원본의 사본은 하나만 남고 다음 사본이 덮으므로, 위의 이름 붙인 백업을 대신하지 않는다.
- **옛 빌드만 되돌리면 안 된다.** v0.15.10 까지의 빌드에는 새 스키마를 거절하는 검사가 없어서, 새 스키마의 DB 를 말없이 연다. 자동 업데이트 타이머를 먼저 멈추고, 옛 빌드와 설치 전에 뜬 백업을 함께 되돌린다.
- 되돌릴 때는 앱과 데몬을 멈추고, 옛 빌드로 바꾸고, 지금의 `ao.db`·`ao.db-wal`·`ao.db-shm` 을 다른 이름으로 옮긴 뒤 백업을 `ao.db` 로 복사한다.

## 11. 동기화 기록

| 날짜 | 태그(커밋) | 이슈 | 충돌 | 원본 마이그레이션 | 원본 변경에 맞춘 LADO 기능 |
|---|---|---|---|---|---|
| 2026-12-02 | v0.15.8 (`5e44c43ff`) | #63 | 157개 파일(내용 145, 두 쪽 추가 5, 지움/고침 7), 덩어리 567개 | 82개 더함(186 → 268), LADO 트랙 변화 없음(`0001`~`0029`) | 아래 목록 |
| 2026-12-03 | v0.15.9 (`b9504148a`) | #80 | 5개 파일(모두 내용 충돌, 백엔드), 덩어리 9개 | 없음(268 그대로), LADO 트랙 변화 없음(`0001`~`0029`) | 아래 목록 |
| 2026-12-24 | v0.16.2 (`d3eb90a81`) | #108 | 141개 파일(내용 140, 두 쪽 추가 1), 덩어리 477개 | 61개 더함(270 → 331), LADO 트랙 변화 없음(`0001`~`0031`) | 아래 목록 |
| 2026-12-07 | v0.15.10 (`cfeeb1d20`) | #92 | 13개 파일(모두 내용 충돌, `ko.json` 포함), 덩어리 23개 | 2개 더함(268 → 270), LADO 트랙 변화 없음(`0001`~`0030`) | 아래 목록 |
| 2026-12-30 | v0.16.3 (`efc71b570`) | #114 | 115개 파일(내용 109, 지움/고침 6), 덩어리 316개 | 35개 더함(331 → 366), LADO 트랙 변화 없음(`0001`~`0031`) | 아래 목록 |

v0.15.8 에서 원본이 코드를 옮기거나 지워 LADO 훅의 자리가 바뀐 것:

- 에이전트 바꾸기(`agent_switching.go`·`agent_switching_chat.go`)를 원본이 provider 전환으로 다시 만들었다(원본 #6588). LADO 관문은 `SwitchTUIProvider` 와 Chat 의 provider 전환 맨 앞으로, 대상 하네스의 LADO 지시문과 Chat 의 도구 서버는 `LadoChatSwitchTarget` 으로 옮겼다. `ladoSafeNativeTranscriptPath` 는 원본이 그 경로를 지워 버렸다.
- 워크스페이스 자산 복사(#22)를 원본이 없앴다(원본 #8701). 걸 곳이 없어 LADO 의 자산 정책(제외 목록, 절대 경로 링크 유지)을 은퇴시켰다. #60 의 `ReuseExistingBranch` 는 남는다.
- Chat 의 자율 턴(#6)은 원본의 provider cycle(`chat.provider.running`·`idle` 활동)이 맡는다. 우리 ACP 쪽 구현은 걷었다.
- 새 작업 창(`GlobalNewTaskDialog.tsx`)을 원본이 `NewTaskNavigator`·새 chat 페이지(`/new`)로 바꿨다(원본 #6733). LADO 모드 프로젝트는 New Task 대화상자로 넘겨 이슈 작업을 만든다.
- 문제 신고는 원본이 `ao triage`(에이전트로 신고)로 다시 썼다. 신고는 포크 저장소로 간다(TDD §11).
- 원본이 가격 매니페스트를 없애고 LiteLLM 목록을 직접 읽는다(원본 #7148). `cloud/` 는 비공개 저장소로 옮겼다(원본 #7352).
- 원본의 타임스탬프 수선이 LADO 표도 돈다. LADO 는 UTC 로 쓰므로 고칠 값이 없다(TDD §4.1).
- 원본이 지역 chat 의 실시간 페이지 읽기(`refreshConversationLivePage`)를 지우고, 닫혔다 열린 chat 만 한 번 읽는다(`refreshLocalConversationOnce`). 채팅 안전망(#39)은 따로 둔 포크 함수가 원본의 첫 페이지 크기로 읽는다. 걸린 읽기는 20초에 끊고, 읽는 사이에 캐시가 바뀌면 그 페이지를 버리고, 원본의 열기 읽기가 도는 동안은 쉰다. 원본은 다시 연 chat 을 읽지 않지만 포크는 한 번 읽는다.
- 원본의 새 PR 보기(개발자 모드 미리보기의 PR 카드와 PR 탭, 아래 버튼 `PRActionButton`)도 AO 병합을 연다. LADO 병합 판단을 `useLadoPRMerge`(`components/lado/LadoPRMerge.tsx`)로 모아 옛 카드·새 카드·PR 탭이 같이 쓴다(TDD §7).
- 원본이 Cloud 프로젝트 설정에도 스크립트·환경·cue 를 띄운다. 오케스트레이터 메모(#50)는 로컬 프로젝트에만 둔다.
- 웹 링크를 그냥 누르면 시스템 브라우저로 여는 포크 규칙(TDD §11)이 원본의 새 링크 시험과 반대라, 그 시험은 수정키 클릭으로 바꿨다.

v0.15.9 의 충돌은 모두 원본 PR 7583(세션마다 관찰을 따로 goroutine 에서 처리, `sendOnce` 의 키별 잠금, 보내기 직전 리뷰 스레드 다시 읽기)과 7613(도구 호출 기록) 자리다. 두 쪽을 다 남겨 풀었다(`git show --remerge-diff <병합 커밋>`).

- `lifecycle/reactions.go`(덩어리 5): 포크의 묶음 상수와 원본의 `reviewThreadRereadTimeout`, `pendingNudge` 의 포크 `commentBatch` 와 원본 `threadID`, 포크의 리뷰 댓글 묶음 루프, 원본 `dropResolvedThreads` 호출 뒤의 포크 묶음·개별 분기, `sendOnce` 뒤의 원본 `nudgeDue` 와 포크 `sendReviewCommentBatch` 를 함께 둔다.
- `daemon/scm_wiring.go`: 포크의 `scmObserverConfig`·`DeliveryAlerts` 로 관측기를 만들고, 원본의 `lcm.SetReviewThreadReader(observer)` 를 `reviewRefresher.Bind` 앞에 둔다.
- `observe/scm/observer.go`: 원본의 `apply` 클로저·`dispatchObservations`·결과 루프를 받고, 포크 훅(`prURL`, 보존 세션은 반응하지 않음, 전달 실패 집계)을 같은 자리로 옮겼다.
- `lifecycle/manager.go`: 원본 7613 의 블록에 포크의 `!resumeFirstSignal` 조건을 넣었다.
- `lifecycle/toolflight_test.go`: 포크의 Chat 시험과 원본의 새 시험을 모두 둔다.

v0.15.9 에서 원본 변경에 맞춘 LADO 기능:

- 전달 실패 집계(#27): 원본이 세션마다 반응을 따로 goroutine 에서 돌려, `deliveryRuns` 맵을 여러 goroutine 이 함께 고치게 됐다(경쟁 검사에서 DATA RACE). 이제 `apply` 는 키별 전달 결과를 잠금이 있는 작은 모음에 적기만 하고, Poll goroutine 이 반응이 끝난 뒤 키 순서대로 센다(`observe/scm/delivery.go` 의 `recordDeliveries`).
- 리뷰 댓글 묶음 잠금(#89): 묶음 전송이 `react.mu` 를 쥔 채 pane 에 쓰고 Chat 배달을 읽어, 한 세션에서 걸리면 다른 세션의 nudge 까지 멈췄다. 원본 `sendOnce` 처럼 PR 단위 키 잠금(`"comment-batch:"+prURL`)을 확인·전송·기록 내내 쥐고, `react.mu` 는 dedup 맵을 읽고 쓸 때만 쥔다(`lifecycle/review_comment_batch_send.go`).
- 묶음의 스레드 다시 읽기: 원본의 보내기 직전 다시 읽기(`dropResolvedThreads`)가 묶음도 거른다. 그사이 해결된 스레드의 댓글은 묶음에서 빠지고, 남은 댓글이 없으면 묶음을 보내지 않는다. 원본 함수에는 `// LADO fork` 훅 두 곳만 두고, 판단은 `lifecycle/review_comment_batch_resolved.go` 에 있다.
- 지시문(원본 PR 9334): 원본 워커 지시의 «Background Work and Monitoring» 절은 그대로 두고, LADO 워커 지시마다 그 작업의 최종 보고 규칙을 붙였다(`service/ladoqueue/final_report.go`). 작업·통합 워커는 PR 을 모두 열고 증거를 쓴 뒤 `ao report --done` 하며 Monitor 없이 CI 를 기다리며 턴을 끝내지 않는다. 파트·병합 워커는 커밋 뒤 바로, 충돌 해결 워커는 push 뒤 바로 보고한다. LADO 오케스트레이터에는 «깨울 것 없이 나중에 확인하겠다며 턴을 끝내지 않는다»를 더했고, 원본의 «최종 보고 뒤 `ao send` 로 모니터 정리 요청» 줄은 게이트가 `LADO_SEND_REFUSED` 로 막으므로 넣지 않았다(TDD §5.1).
- Sentry 서버 오류 코드(원본 PR 9378): 원본 시험 `TestServerFaultCodesAreSafeForSentry` 가 백엔드 소스에서 서버 오류로 답하는 코드를 모두 찾아 Sentry 스크러버의 `safeErrorCodes` 에 있어야 한다고 본다. LADO 서비스의 코드 49개가 없어 실패했다. 원본 `faultcodes.go` 와 같은 꼴로 포크 파일 `observe/sentryobs/lado_codes.go` 의 `init` 에서 더한다. 새 LADO 서버 오류 코드는 이 파일에 적는다(시험이 빠진 코드를 보여 준다).
- 원본 #9468(ACP 원격 취소를 «실패» 대신 «중단»으로) 판단: 이제 -32800 으로 끝난 턴은 `Interrupted` 다. LADO 감시의 `ownerStopped()`(`ladowatch/service.go:321-326`)는 `Interrupted` 를 «사람이 멈춤»으로 읽고 네 곳을 막는다. 멈춤 nudge(`ladowatch/watch.go:202-207`), 재시작 재개(`restart.go:68-74`), 사용 한도 재개(`watch.go:106-110`), «주인 대기» 알림(`awaiting.go:47-48`)이다. 그래서 알림이 가는 것은 PR 이 열리기 전의 멈춤 경보뿐이다. acp-go-sdk 는 핸들러가 `context.Canceled` 로 끝나면 이유를 묻지 않고 -32800 을 보내고, 스키마도 이 코드를 종료·자원 부족의 중단에 쓴다고 적는다. 사람이 Stop 을 누르지 않아도 에이전트나 지속 호스트가 끊은 턴이 «사람이 멈춤»으로 읽힐 수 있다. 동기화 PR 은 원본이 깨는 코드만 고치고, 턴 상태만으로는 사람의 Stop 과 원격 종료를 가를 수 없어 이 PR 에서는 바꾸지 않았다. 후속 후보: `ownerStopped` 가 사람의 Stop 만 보게 Stop·interrupt 요청 기록으로 판정한다.

v0.15.10 의 충돌 13개 파일은 두 쪽을 다 남겨 풀었다(`git show --remerge-diff <병합 커밋>`). 원본 비병합 커밋은 59개다.

- `AGENTS.md`·`CLAUDE.md`: `~/.ao` 규칙 문단에 쓰기 예외 셋(Chrome 네이티브 메시징 매니페스트, 원본의 `ao service install` 사용자 서비스 파일, 포크의 로그인 시 시작)을 모두 둔다.
- `cli/root.go`: 원본 `StartDetached`·`ao serve`·`ao service` 와 포크 `DoctorGitLabHostRESTBase`·`ao board` 를 함께 둔다.
- `daemon/daemon.go`: 포크의 병합 뒤 세션 끝내기(`EndMergedSessionsAfterRestart`) 뒤에 원본의 시작 단계 측정(`restore.done`)을 둔다.
- `daemon/lifecycle_wiring.go`: 원본 `PersistChatEffort` 와 포크 LADO 메서드를 함께 둔다.
- `httpd/controllers/prs.go`·`service/pr/errors.go`: import 만 겹쳤다. 원본 `internal/errors` 와 포크 import 를 함께 둔다.
- `session_manager/interface_transition.go`·`manager.go`: 포크가 나눈 함수 구조(`nativeHistoryExists`, `stopAgentKeepingSession`)에 원본의 `errors.Errorf` 를 적용했다. `prepareWorkspace` 는 원본의 복원 인자 위에 포크 `applyLadoSetupHome` 을 맨 앞에 둔다.
- `frontend/forge.config.ts`: 포크 homepage 와 원본 `SESSION_PROTOCOL_MIME_TYPE` 을 함께 둔다(deb·rpm 패키지용).
- `frontend/src/main.ts`: 포크의 글자 크기 리스너와 원본의 종료 의견 창 리스너를 함께 둔다.
- `ChatComposer.tsx`: 포크의 `/clear` 메모 결과와 원본의 `SEND_REJECTION_CODES` 를 함께 둔다.
- `ko.json`: 손으로 풀지 않고 10개 로캘을 키 단위 3방향 합치기로 다시 만들었다(§3). 원본이 지운 키 13개를 따라 지웠고, ko 에서 두 쪽이 다르게 바꾼 `settings.cliLink.*` 8개는 원본 한국어를 골랐다(원본 9023 이 화면 뜻을 바꿨다).

v0.15.10 에서 원본 변경에 맞춘 LADO 기능:

- 계정 이동(원본의 사용량 한도 때 다른 계정으로 옮기기): 손으로 옮기기와 한도 때 옮기기가 모두 `StartAccountTransition` 에서 시작한다. 맨 앞에서 LADO 관문(`authorizeLadoExecutionChange`)을 묻고, LADO 실행(계획 워커 포함)은 `LADO_EXECUTION_FIXED` 로 거절한다. 보통 세션과 오케스트레이터는 원본대로 옮겨진다(`session_manager/agent_account.go`). 거절된 자동 이동은 원본의 `stayOnAccount` 로 그 계정에 남고, 재개가 한도로 거절될 때의 이동(원본 9053)은 `CHAT_USAGE_LIMITED` 로 끝난다.
- 사용량 한도 자동 재개(원본 `SetTurnAutoResume`·`ResumeUsageLimitedTurns`): LADO 실행의 한도 재개는 ladowatch 만 한다. 확인된 LADO 실행에서 동의를 켜면 `ErrUsageLimitAutoResumeInvalid` 로 거절하고(끄기는 허용), #92 전에 걸린 동의는 재개 때 재시도 턴을 만들지 않고 끈다. LADO 판정을 못 읽으면 감싸지 않은 일시 오류로 끝나 동의가 남는다. 계획 워커는 ladowatch 가 재개하지 않으므로 원본 자동 재개를 그대로 쓴다. 동작 변화: 깨우기 설정이 꺼졌거나 재개 3회에 닿았거나 사람이 멈춘 LADO 워커에도 이제 사람이 자동 재개를 켤 수 없다. 관문의 선택 메서드 `ResumesUsageLimit`(`service/ladogate/gate.go`)를 `service/chat/lado_gate.go` 가 `ReadOnlySession` 과 같은 꼴로 묻는다.
- 고른 모델·effort 로 다시 띄우기(원본 9403 `RestoreWithSettings`): 고른 값이 있으면 LADO 실행에서 `LADO_EXECUTION_FIXED` 로 거절한다. 고른 값이 없는 복원은 지금처럼 `authorizeLadoRestore` 만 묻는다. 관문이 막는 것은 계정 이동과 고른 값으로 다시 띄우기이고, Chat 턴별 모델 변경은 #111 부터 같은 코드로 거절하며 effort 변경은 허용한다(TDD §6.4). 원본이 지운 `RestoreWithMode` 를 부르던 포크의 오케스트레이터 복원(`service/session/service.go`)은 `RestoreWithSettings(…, RestoreSettings{})` 를 부른다.
- 새 lint 규칙(원본 9644·9801·9802, 표준 `errors` 와 `fmt.Errorf` 금지): `backend/.golangci.yml` 에 `# LADO fork` 제외 규칙 하나를 두어 이름이 `lado` 로 시작하는 파일·폴더에서 `internal/errors` 문구의 지적만 뺀다. 다른 규칙(`exec.Command` 금지 포함)은 그대로다. 이름에 lado 가 없는 포크 파일 12개와 원본 파일 안의 포크 훅 줄 4개는 원본처럼 `internal/errors` 로 옮겼다. 새 LADO 코드의 규칙은 TDD §1.1 에 있다.
- 텔레메트리 기본값(TDD §11): 원본이 충돌 없이 더한 nightly Sentry DSN 둘(원본 9630)과 `ao serve` 의 PostHog 키(원본 8799)를 비웠다. `serveEnv` 의 `AO_TELEMETRY_REMOTE` 기본값은 출시 판도 `off` 다. 사용자가 명시한 값은 그대로 이긴다.
- 데스크톱 세 기능(원본 9023 `ao` 명령 링크, 8035 OS 딥링크, 9269 자동 업데이트 기본값): 코드는 바꾸지 않았다. 이 설치본의 조건(옛 앱 상태 표지, 로그인 셸 PATH 의 `~/.local/bin/ao`, 꺼 둔 `update-settings.json`)은 원본 시험이 덮는다. 원본이 nightly 설치본에서만 본 «이미 있는 업데이트 설정은 그대로»는 정식판 설치본 시험 하나를 더했다(`auto-updater.test.ts`). 실제 동작은 설치 뒤 확인으로 본다(PR #92 의 «병합 뒤 할 일»).

v0.16.2 는 원본 `main` 을 통째로 올린 첫 동기화다(§1). 비병합 커밋 1,089개, 두 쪽이 갈라진 뒤 원본이 바꾼 파일 5,406개다. 충돌 파일마다의 해결은 PR #109 설명에 있다.

v0.16.2 에서 원본이 다시 만들거나 옮겨 LADO 훅의 자리가 바뀐 것:

- 리뷰·CI·충돌 알림을 원본이 한 메시지로 묶는다(`lifecycle/batch.go`). 포크의 리뷰 댓글 묶음(#89, 파일 셋)을 지우고 원본 묶음을 쓴다. 워커 자신의 답글 거르기(#48)·댓글 상한(#89)·`ao pr resolve-comments` 안내(#85)는 `lifecycle/lado_review_feedback.go` 에 남는다. 원본은 모든 세션의 리뷰 알림을 잠금 하나로 막아, 세션별 잠금으로 바꿨다.
- 관측기의 보존 세션 규칙(#53)은 `observe/scm/lado_retained.go` 로 옮겼다. GitLab 의 대기 중 CI 를 다시 읽는 규칙(#83)은 원본이 모든 PR 로 넓혀 지웠다.
- 채팅 작성 칸의 `/`·`@` 메뉴를 원본이 단계로 바꿔, `@browser` 를 칩 한 종류로 옮겼다. `/clear` 는 데몬이 바로 비우는 포크의 것이 이긴다.
- 멈춘 채팅의 provider 전환이 새 길(`session_manager/chat_cold_switch.go`)로 갈라져, 대상 에이전트용 LADO 지시문·서버·설정 홈을 그 길에도 달았다.
- 원본이 Cues 를 지웠다(원본의 자동화가 대신한다). 사용자가 만든 cue 도 사라진다. LADO 는 cue 를 쓰지 않는다.

v0.16.2 에서 원본 변경에 맞춘 LADO 기능(결정은 이슈 #108 의 계획 1~12):

- **Orchestrator V2 는 쓰지 않는다.** LADO 의 지시문·보고 전달·승인 창이 V1 위에 있어, 읽기는 늘 V1 이고 바꾸는 요청은 `LADO_ORCHESTRATOR_V2_UNSUPPORTED` 로 거절한다. 설정 줄도 그리지 않는다.
- **병합 뒤 닫기를 세션으로 가른다.** 원본은 이제 병합된 워커를 기본으로 정리한다. LADO 가 시작한 세션은 포크의 닫기만 쓰고(고정·앱 설정·남은 백그라운드 명령이 막지 못한다), 그 밖의 세션은 원본 규칙을 그대로 쓴다(TDD §5.3).
- **관문을 새 길마다 단다.** 서브에이전트, 다른 컴퓨터·Cloud 로 옮기기, 자동화의 «세션 이어 가기»와 웹훅, 저장소 더하기, 사용자 커넥터, 관리자 병합, 새 PR 메뉴의 병합(TDD §1.2·§6). AO 가 스스로 보내는 CI 실패·충돌·리뷰 알림은 막지 않는다.
- **지시문.** 원본이 상시 지시문을 줄여 LADO 가 바꿔 쓰던 문장이 사라졌다. 바꿔 쓰는 글과 빼는 글을 한 목록에 두고, 원본 지시문에 정말 있는지 보는 시험(`TestLadoPromptReplacementsMatchAOText`)을 더했다. 원본의 새 절 «Subagents»·«Project Instructions» 는 LADO 워커 지시문에서 뺀다.
- **DB.** `reports.project_id` 는 원본의 꼴(빈 문자열)로 맞추고, 원본이 모든 워커에 켜는 «병합되면 닫기» 값에서 LADO 세션의 0 을 지킨다(TDD §4.1).
- **원본으로 바뀌거나 보내는 길.** `ao update` 와 호스트의 자기 업데이트는 원본 설치 스크립트를 돌리므로 막았다(TDD §11). 텔레메트리 기본값은 꺼진 그대로다.
- **Claude in Chrome** 은 원본에도 생겼지만 LADO 설정이 마지막에 정한다. 원본 카드와, 설정이 바뀌면 채팅을 다시 시작하는 배선은 뗐다.
- 원본의 새 규칙 셋을 따른다: 모든 명령의 `--json`(`cli/lado_json.go`), 디자인 토큰, 넓어진 `internal/errors` lint. `AGENTS.md` 의 «주석 금지»·«시험은 기본으로 남기지 않음» 에는 `(LADO fork)` 예외를 달았다.
- 훅 유실 점검에서 새로 찾은 것: 4,000자가 넘는 리뷰 묶음이 worktree 에 파일로 남아 LADO 검증이 `worktree_dirty` 로 기다리던 것, SSH 포트가 있는 GitLab 원격을 다른 저장소로 보던 것, 새 화면(빠른 상세 창)의 병합 버튼과 `lado/` 파일 표시, 원본이 옮긴 터미널 바탕색.
- 채팅 리뷰어의 제출: 원본이 `claude-agent-acp` 를 0.118.0 으로 올려 권한 요청에 종류(`kind`)와 도구 이름이 빠진다. 리뷰어의 권한 정책은 명령 실행만 허용하므로 제출이 모두 거절된다. 원본이 v0.16.2 뒤에 고친 부분을 미리 옮겼다(§6).
- 백그라운드 작업 보고(💻 표시와 멈춤 감시가 쓴다): 새 `claude-agent-acp` 는 자기 작업 목록에 포그라운드 호출도 담는다. 포크 패치가 그 목록 대신 원본이 따로 관리하는 백그라운드 목록(`aoBackgroundLive`)을 읽게 바꿨다.
- i18n: 원본이 지운 키 251개 가운데 우리 코드가 쓰는 3개(`confirm.closeEsc`, `inspector.unresolvedCount`, `usage.view.windows`)를 남겼다. `ko.json` 에서 두 쪽이 다르게 바꾼 키는 15개다.

v0.16.3 은 v0.16.2 바로 다음 정식판이다. 비병합 커밋 797개, 원본이 바꾼 파일 4,033개다. 충돌 파일마다의 해결은 PR #119 설명에 있다.

v0.16.3 에서 원본이 다시 만들거나 지워 LADO 훅의 자리가 바뀐 것:

- 원본이 봇 기능을 지웠다(`session_manager/bot*.go`, 마이그레이션 `drop_bots`). 봇 파일 넷의 포크 훅은 함께 없앴다. 같은 훅은 서브에이전트와 채팅 경로에 그대로 있다.
- 원본이 tmux 를 걷어 냈다. 세션은 pty-host 가 맡고 앱 빌드는 tmux 를 빌드하지 않는다. LADO 의 리뷰어 닫기·워커 화면·도구 줄이기는 이미 pty-host 기준이라 판정 코드는 그대로이고, 지시문과 계획 글의 tmux 문구만 고쳤다.
- 원본이 지침 파일을 영역별로 나눴다(`backend/`·`frontend/`·`packages/mobile/` 의 `AGENTS.md` 와 `CLAUDE.md`). 포크 항목 다섯은 루트와 `backend/AGENTS.md` 에 두었다. 루트 `CLAUDE.md` 의 첫 줄 `@AGENTS.md` 는 그대로다.
- 원본이 문서 사이트를 다시 만들어 `content/cli.mdx` 의 포크 안내가 `content/cli/index.mdx` 로 옮겨졌다.
- 옛 인스펙터 카드가 사라져, 병합 버튼의 LADO 판단(`useLadoPRMerge`)은 새 카드와 PR 탭에만 있다.
- 미리 받아 둔 급한 수정(원본 PR 11883)의 본판이 실렸다. `acp/client.go` 는 원본 판이다(§6).
- 첨부를 무시 목록에 넣는 일은 원본이 같은 구현(`ignoreWorkspaceAttachments`)을 넣어 포크 파일 `attachmentstore/lado_ignore.go` 를 지웠다. 시험은 남겼다.
- 원본이 워커 소식 말풍선을 다시 그렸다. 이름과 시각이 본문 첫 줄에 떠 있지 않고 말풍선의 머리 줄에 놓인다. 그 줄의 줄 높이를 맞추던 훅(#82, `WorkerUpdates.tsx`)은 대상이 없어져 없앴고, 새 말풍선은 줄 높이 규칙이 이미 덮는 `chat-bubble` 모양이다.

v0.16.3 에서 원본 변경에 맞춘 LADO 기능(결정은 이슈 #114 의 계획 1~13):

- **채팅 세션의 훅.** 원본은 채팅으로 도는 Claude Code 세션에 훅을 설치하지 않는다. LADO 는 매처 없는 `PreToolUse`·`PermissionRequest` 훅으로 워커의 명령을 관문에 묻는다. LADO 표식이 있는 채팅 세션(실행·계획 워커, 정원사, 빌린 서브에이전트)에는 그 둘을 다시 단다(`claudecode/lado_chat_hooks.go`).
- **Orchestrator V2 는 여전히 쓰지 않는다.** 원본이 더한 읽기(`LoadOrchestratorMode`)도 늘 V1 을 돌려준다.
- **앱 설정의 기본 권한·모델**(원본의 새 설정)은 LADO 가 시작한 세션에 넣지 않는다. LADO 실행은 승인된 설정으로만 돈다.
- **내장 ao 도구의 HTTP 전송**은 stdio 전송과 같은 LADO 거절 코드를 낸다.
- **관문을 새 길마다 단다.** 다른 에이전트로 이어 가기(`SwitchAndContinue`)와 Codex 목표의 시작·재개는 `LADO_EXECUTION_FIXED` 로 거절한다. LADO 모드 프로젝트의 새 대화 화면은 에이전트를 미리 띄우지 않는다. 자동 시작 차단기(같은 시작 실패가 세 번이면 멈춤)는 LADO 가 시작한 spawn 을 세지 않는다. 다른 컴퓨터의 에이전트 세션이 보낸 send 는 `LADO_SEND_REFUSED` 다. Cloud 에서 받는 옮기기(`ImportMove`)는 브랜치를 놓기 전에 거절한다. LADO PR 에는 «Bypass and merge» 메뉴를 보이지 않는다.
- **종료 뒤 재개.** 원본은 앱 종료 때 멈춘 세션을 다음 시작에 스스로 잇는다. LADO 가 시작한 세션은 여기서 뺐다. LADO 의 재시작 재개(#48)가 한 번만 켜고 «이어서 하라»를 한 번만 보낸다.
- **병합된 워커 바로 보관.** 원본의 턴 끝 보관과 시작 때 보관은 LADO 세션에 돌지 않는다. 원본이 `KillMerged` 에 넣은 보류(고정, 질문 대기)가 LADO 의 닫기(#60)를 막지 않게 했다.
- **앱을 꺼도 도는 데몬.** 원본도 이제 데몬을 남긴다. 포크의 Background 설정 기본값 세 자리는 유지하고 종료 처리는 원본 것을 쓴다. 앱이 띄우지 않은 데몬(`ao serve`)은 사람 확인(presence)이 필요한 승인을 거절함을 실제 데몬 시험으로 고정했다. 리눅스에서 창을 닫으면 앱이 창 없이 남는다. 데몬까지 끝내는 명령은 `ao stop` 이다(`AGENTS.md`). 앱을 다시 켜면 남아 있던 데몬에 붙지 않고 그 데몬을 조용히 내린 뒤 새로 띄운다(`frontend/src/shared/daemon-takeover.ts` 의 `browserDaemonOwnershipDecision`: 앱 실행 ID 가 다르면 바꾼다. v0.16.2 에도 있던 원본 동작이다). 그래서 다시 켠 앱이 말을 거는 데몬은 늘 그 앱이 띄운 것이고 사람 확인도 그대로 된다(격리 개발 앱 실측, «확인 기록»).
- **지시문.** 원본은 보고할 곳이 없는 워커에서 «Worker Reports» 절을 뺀다. LADO 는 워커 보고를 직접 읽으므로 LADO 가 시작한 워커는 늘 받는다. 관리자 병합 문장(`ao pr merge --admin`)은 LADO 워커 지시문에서 뺀다. 원본의 «PR 을 올리면 턴을 끝내고 감시를 새로 시작하지 마라»는 그대로 두었고, LADO 작업 글이 완료 보고 전에 Monitor 로 CI 를 보도록 허용하는 것도 그대로다.
- **lint 와 층 규칙.** 원본이 디자인 lint·hooks lint·문서 링크 검사를 막는 검사로 올리고 백엔드의 층 규칙을 넓혔다. 예외와 기준선을 더하지 않고 LADO 코드를 고쳤다(§3 의 6·7단계).
- **보존 세션의 PR 관측(#53).** 원본이 관측기의 세션 읽기를 살아 있는 세션만으로 좁혔다(`ListLiveSessions`). 충돌 없이 합쳐졌지만 LADO 가 아직 정산하지 않은 끝난 세션의 PR 을 더는 읽지 않게 됐다. 보존 세션을 ID 로 읽게 고쳤다(`observe/scm/lado_retained.go`). 포크 시험 넷이 잡았다.
- **LADO 변경 알림의 화면 새로 고침.** 원본이 변경 알림을 받을 때 «밀린 것이 있을 때만» 새로 고침을 예약하게 바꿨다. 충돌 없이 합쳐졌지만 LADO 의 대기 목록은 그 조건에 없어서, LADO 작업만 바뀐 알림은 작업 줄·계획·규칙 화면을 새로 고치지 않게 됐다. LADO 만 바뀐 알림도 예약하게 고쳤다(`event-transport.ts`). 포크 시험 셋이 잡았다.
- **`@` 제안의 낡은 선택 거절.** 원본이 작성 칸의 제안 선택을 «지금의 제안 목록과 맞대기»로 바꿨다. `@browser` 행(#40)은 클릭된 행을 함께 넘기는데, 충돌을 풀며 그 행을 그대로 믿게 써서 원본의 거절이 꺼졌다. 클릭된 행은 값이 같은 행을 가르는 데만 쓰게 고쳤다(`ChatComposer.tsx`). 원본 시험이 잡았다.
- **화면 시험의 기대.** 원본이 승인 카드의 이름을 질문 문장으로, 자동 메시지의 이름표를 «Automation update»·«Message from …» 으로 바꿨고 대화 화면이 계정 조회 훅을 쓰게 했다. 포크 시험(작성 칸의 승인 대기 #39, LADO 전달 이름표, `/clear` 앞 접기, 줄 높이)의 기대와 준비를 맞췄다. 원본의 새 시험 둘(대화의 웹 링크, Cloud 워커의 링크)은 포크의 링크 규칙(그냥 클릭은 시스템 브라우저, TDD §11)에 맞춰 수정키 클릭으로 바꿨다.
- **선택 도구 모음의 화면 시험.** 원본이 대화에서 글을 골랐을 때 뜨는 도구 모음을 높이 126px 의 입력 상자로 키웠다. 상자는 첫 줄 위에 자리가 있을 때만 위에 놓이는데, 포크는 채팅 줄 높이가 1.32 라(#82, 원본 1.58) 원본 시험이 고르는 넷째 문단이 13px 위에 있어 상자가 아래로 뒤집혔다. 제품 동작은 원본 그대로이고, 원본의 Playwright 시험 하나(`files-ask-in-chat.spec.ts`)가 여섯째 문단부터 고르게 했다.
- **계정 한도는 Claude·Codex 계정만.** 원본이 OpenCode 에 계정을 들였다. LADO 의 계정 한도는 키 해석·수동 해제·알림 이름이 Claude 와 Codex 만 안다. 그래서 그 밖의 제공자(OpenCode, 그리고 v0.16.2 부터 계정이 있던 Agy)에는 계정 키를 만들지 않는다. 그 세션이 한도에 닿으면 그 워커만 쉰다.
- **밖으로 보내는 것.** 새 전송 자리와 Wrapped 2026 을 확인했다. 원본의 Sentry·PostHog 키는 제품 코드에 없고 기본값은 꺼짐이다(TDD §11).
- **DB.** 원본 마이그레이션 35개가 더해졌고 LADO 트랙과 행은 그대로다. 새 도우미는 필요 없었다(TDD §4.1).
- i18n: 원본이 지운 키(로캘마다 591~599개)를 모두 따라 지웠고 남긴 키는 없다. `ko.json` 에서 두 쪽이 다르게 바꾼 키는 2개이고 원본 값을 골랐다(`settings.coder.urlLabel`·`urlHint`).

## 확인 기록

2026-12-01 에 다음을 실제로 돌려 확인했다.

- 원본 태그: `git for-each-ref refs/remotes/inc/tags/`. v0.15.5 `523efd8ac`, v0.15.6 `65dfabd44`, v0.15.7 `09decae43`, v0.15.8 `5e44c43ff`. `v0.15.8-rc.1` 도 `5e44c43ff`.
- 포함 관계: `git merge-base --is-ancestor` 로 v0.15.5 ⊂ v0.15.6 ⊂ v0.15.8, v0.15.7 ⊂ v0.15.8.
- 릴리스 노트: `gh release view v0.15.8 -R OrchestratorInc/agent-orchestrator` 와 `gh pr view 9251 -R OrchestratorInc/agent-orchestrator`.
- v0.15.8 의 규모: `git diff --name-only origin/main...refs/remotes/inc/tags/v0.15.8` 7,007개 파일, `git rev-list --count --no-merges origin/main..refs/remotes/inc/tags/v0.15.8` 1,187개 커밋.
- 새 워크플로 9개: `git ls-tree` 로 v0.15.8 과 우리 `main` 의 `.github/workflows/` 를 비교했고, 각 파일을 `git show` 로 읽었다.
- 원격 설정 명령: 임시 저장소에서 시험했다(§2).
- 동기화 병합과 검토 명령: 임시 저장소에서 충돌이 나는 태그를 `--no-ff` 로 합치고, 병합 앞·뒤에 커밋을 하나씩 두었다. `git log --no-merges <head> --not <merge-base> <태그 커밋>` 이 우리 커밋 둘만 보였고, `git show --remerge-diff` 가 충돌 해결을 보였다.
- LJY981008 포크: `git merge-base refs/remotes/upstream/main refs/remotes/inc/main` 이 `55b02b848`. 번호는 `gh api repos/LJY981008/agent-orchestrator-fork/contents/...` 와 `gh pr view 112 -R LJY981008/agent-orchestrator-fork --json files` 로 읽었다.
- DB 백업: 쓰는 연결을 연 채 WAL 에만 쓰기를 남긴 임시 DB 에서, 위 Python 명령의 사본에는 1,000행이 있었고 `cp` 한 `ao.db` 에는 표가 없었다.

2026-12-03 에 v0.15.9 동기화(#80)로 다음을 확인했다.

- 원본 태그: `git log -1 --format=%H refs/remotes/inc/tags/v0.15.9` 가 `b9504148a7f87ec8e3f1ba7284870dfe63bfe406`(원본 PR 9510 의 병합), `git merge-base origin/main refs/remotes/inc/tags/v0.15.9` 가 v0.15.8 `5e44c43ff`.
- v0.15.9 의 규모: `git diff --name-only origin/main...refs/remotes/inc/tags/v0.15.9` 211개 파일, `git rev-list --count --no-merges origin/main..refs/remotes/inc/tags/v0.15.9` 46개 커밋. 원본 마이그레이션과 `.github/` 는 바뀌지 않았다.
- 충돌: `git show --remerge-diff <병합 커밋>` 에 5개 파일, `<<<<<<<` 9개(reactions.go 5, 나머지 넷 1개씩). 이슈 #80 본문의 «7덩어리»는 같은 본문 표의 합(9)과 다른 셈 착오다.

2026-12-07 에 v0.15.10 동기화(#92)로 다음을 확인했다.

- 원본 태그: `git log -1 --format=%H refs/remotes/inc/tags/v0.15.10` 이 `cfeeb1d2059b24d75a295456751de4f2af0b0d9d`(원본 PR 9849 의 병합), `git merge-base origin/main refs/remotes/inc/tags/v0.15.10` 이 v0.15.9 `b9504148a`.
- v0.15.10 의 규모: `git diff --name-only origin/main...refs/remotes/inc/tags/v0.15.10` 979개 파일, `git log --oneline --no-merges b9504148a..refs/remotes/inc/tags/v0.15.10 | wc -l` 59개 커밋. 원본 마이그레이션 2개(`20261128055914527_lifetime_work_session_count.sql`, `20261205090000000_session_state_rollup.sql`)가 더해졌고 `.github/` 는 바뀌지 않았다.
- 충돌: `git show --remerge-diff <병합 커밋>` 의 `<<<<<<<` 23개(manager.go 7, root.go·CLAUDE.md·interface_transition.go·forge.config.ts 2개씩, 나머지 여덟 파일 1개씩). 다시 합친 diff 의 파일은 14개로, 충돌 13개 파일과 i18n 로캘 파일 하나다.
- 로컬 시험의 환경 함정 둘: 이 기계에 깔린 `glab` 이 빈 설정에서 gitlab.com 을 부르다 멈춰 `daemon` 의 `TestWireLadoWorkStartsTheVerifier` 가 시간을 넘긴다. 또 `moshi-hook` 이 열린 로컬 포트에 `GET /` 를 보내 `cli` 의 호출 수 시험이 흔들린다. 둘 다 origin/main 에서도 같다. 즉시 실패하는 가짜 `glab` 을 PATH 앞에 두고, `unshare -rn` 네트워크 이름공간 안에서 원래 uid 로 돌려 피했다.

2026-12-24 에 v0.16.2 동기화(#108)로 다음을 확인했다.

- 원본 태그: `git rev-parse refs/remotes/inc/tags/v0.16.2^{commit}` 이 `d3eb90a81d179d9814e5ad280face59c8a16aed4`(원본 PR 11705 의 병합), `git merge-base origin/main refs/remotes/inc/tags/v0.16.2` 가 v0.15.10 `cfeeb1d20`.
- 원본 `main` 을 통째로 올린 판: `git rev-list --count --no-merges cfeeb1d20..d3eb90a81` 1,089개 가운데 `--not refs/remotes/inc/main` 으로 남는 것이 5개.
- 규모: `git diff --name-only origin/main...refs/remotes/inc/tags/v0.16.2` 5,406개 파일, 원본 마이그레이션 61개, `.github/` 10개 파일(새 워크플로는 `host-packages.yml` 하나).
- 충돌: 141개 파일, `<<<<<<<` 477개. 시험 병합의 셈과 실제 병합의 셈이 같았다.
- 훅 유실: 포크가 고친 원본 파일 290개(새 파일·LADO 파일·생성 파일·i18n 은 뺌)에서 포크가 더한 줄 11,415개를 HEAD 에서 찾았다. 같은 파일에 10,800개, 다른 파일로 옮긴 것 110개, 없는 것 505개. 505개를 모두 읽어 «원본 구현으로 바뀜·옮김·꼴만 바뀜» 으로 나눴고 빠진 것은 없었다.

2026-12-30 에 v0.16.3 동기화(#114)로 다음을 확인했다.

- 원본 태그: `git rev-parse refs/remotes/inc/tags/v0.16.3^{commit}` 이 `efc71b570b2dac30db5f6f4acea2c6c8e7388987`(원본 PR 13617 의 병합), `git merge-base origin/main refs/remotes/inc/tags/v0.16.3` 이 v0.16.2 `d3eb90a81`.
- 규모: `git diff --name-only origin/main...refs/remotes/inc/tags/v0.16.3` 4,033개 파일, `git rev-list --count --no-merges d3eb90a81..efc71b570` 797개 커밋, 원본 마이그레이션 35개, `.github/` 25개 파일(새 워크플로 셋).
- 충돌: 115개 파일(지움/고침 6개 포함), `<<<<<<<` 316개. 계획 때의 시험 병합과 실제 병합의 셈이 같았다.
- 훅 유실: `git grep -c "LADO fork"` 가 `main` 의 802개 파일 1,304건에서 줄어든 파일은 11개이고 모두 «옮김·없앰»이다(TDD §1.2 의 맺음 문단). TDD §1.2 표의 줄을 스크립트로 HEAD 의 파일·이름과 맞댔다.
- 건수가 못 잡은 것: 충돌 없이 합쳐진 원본 변경 둘이 LADO 동작을 바꿨고(보존 세션의 PR 관측, OpenCode 계정 키) 포크 시험 다섯이 잡았다. 초안 PR 의 `build-test` 와 로컬 전체 `go test ./...` 에서 같이 실패했다.
- `doc-links`: 세션의 worktree 에서는 통과했고 CI 의 깨끗한 체크아웃에서 6건 실패했다. Orchestrator 가 worktree 에 쓰고 그 안에서만 무시하는 `.claude/settings.local.json` 을 포크 문서가 가리켜서다. 루트 `.gitignore` 에 그 경로를 더해 풀었다.
- 전체 Go 시험(CI 처럼 환경 변수를 걷고): `go test -count=1 -json ./...` 371개 패키지 가운데 통과 341·시험 없음 28·실패 2, 시험은 통과 37,502·skip 141·실패 1. 실패 둘은 병합 탓이 아니다. `internal/service/ladoverify` 의 `TestStartCancelsLeftoverCheckRuns` 는 부하가 있을 때 한 번 흔들렸고(패키지는 `main` 과 같다; 다시 돌린 `-count=300`, `-race -count=150 -cpu=1,4`, `main` 사본의 `-count=300` 모두 통과), `internal/cli` 는 이 기계의 `moshi-hook` 이 시험 서버에 요청을 보내 패닉이 났다(`main` 사본에서도 같고, 네트워크를 막은 이름공간에서는 통과). `go vet ./...`·`go vet -race ./...` 통과, golangci-lint v2.14.0 `0 issues`, `-tags e2e` 의 CLI 시험 14개 통과.
- 전체 vitest(네 조각을 하나씩): 처음에 27건 실패(§3 의 7단계)했고 고친 뒤 26,290건 가운데 통과 26,283·skip 6·실패 1. 남은 1건은 원본의 새 시험 `CloudWorkspaceExplorer.test.tsx` 의 초점 단언으로, 원본 태그 그대로의 사본에서도 같은 오류로 실패한다(초점을 다음 프레임에 준다). `npm run frontend:typecheck`·`typecheck:e2e`·`lint:design`·`lint:hooks`·`lint:types`·`lint:deps` 통과, mobile 720개 파일 8,346건, product-ui 12개 파일 198건, config 시험 여섯 51건 통과.
- renderer-smoke(표시된 235건, 작업자 4): 첫 실행은 통과 232·재시도에서 통과 2·실패 1. 실패 1건은 포크의 줄 높이가 원본 시험의 전제를 깬 것이라 시험을 맞췄고(§11 «선택 도구 모음의 화면 시험»), 고친 뒤 따로 돌려 3/3 통과했다. 둘째 실행은 통과 230·재시도에서 통과 4·실패 1(`remote-host-retry.spec.ts` 의 한 시험)이고, 그 시험은 원본 태그 사본에서도 파일 순서대로 돌리면 3/3 실패한다. 재시도에서 통과한 시험들은 따로 돌리면 통과했다. 이 기계에서는 실행마다 다른 시험이 흔들리므로, 이 차선의 판정은 ready 로 바꾼 PR 의 CI(고정된 Playwright 컨테이너)로 한다.
- 표시 없는 Playwright 시험 하나(`files-ask-in-chat.spec.ts` 의 «a highlight across removed and added lines quotes both, with markers»)는 앞 시험이 실패한 직후에 돌 때 포크에서만 실패했다(따로 돌리면 3/3 통과). Enter 를 누르는 순간 초점이 아직 diff 보기에 있고 작성 칸에는 조금 뒤에 온다. 원본 태그에서는 그 순간 이미 작성 칸에 있다. CI 가 돌리지 않는 시험이라 이번에는 고치지 않고 적어 둔다.
- 실제 DB 사본(963MB, `mode=ro` 로 뜬 사본에 데몬 없이 `sqlite.Open` 만 부르는 임시 시험): 원본 마이그레이션 331 → 366, LADO 트랙 31 그대로, LADO 표 61개의 17,189행은 행 수와 내용이 그대로, 세션 106개(살아 있는 7개)도 그대로였다. 봇 표 셋은 0행이었다. `integrity_check`·`foreign_key_check` 는 아무것도 내지 않았다. 첫 `Open` 1.2초, 둘째 0.06초. 디스크는 `ao.db` 가 2MB, 원본이 만든 사본이 963MB 늘었다. 사본 폴더는 재고 나서 지웠다.
- 앱 빌드: PATH 에 `bison`·`yacc`·`byacc` 가 없는 채로 `cd frontend && npm run build:acp-runtime`(7초)과 `npm run prepackage`(17초)가 exit 0. `prepackage` 가 도는 단계는 `cloudflared:prepare`, `build:acp-runtime`, `build:browser-extension`, `browser-runtime:prepare`, `build:daemon` 이고 tmux 단계는 없다.
- 격리 개발 앱(Xvfb, 격리 D-Bus·자료 폴더·포트, 다섯 번 실행; 설치본의 기본인 Background 켬은 `AO_KEEP_DAEMON=1` 로 만들었다 — 개발 빌드는 기본으로 데몬을 남기지 않는다). Background 켬: 창을 닫으면(WM_DELETE_WINDOW) 창만 사라지고 앱 프로세스와 데몬이 남는다. «Quit Orchestrator Completely»(Ctrl+Q 뒤 «종료» 확인)는 두 번 모두 앱만 끝내고 데몬은 남겼다(`/healthz` 200, run file 그대로). 앱 프로세스를 강제로 죽여도 데몬은 남았다. `ao stop` 은 데몬을 끝냈고(포트 닫힘, run file 지워짐, `ao status` 가 stopped) 창 없이 남은 앱은 32초 동안 데몬을 다시 띄우지 않았다. Background 끔: «Quit Orchestrator Completely» 가 데몬까지 끝냈다. 앱을 다시 켜면 두 번 모두 남아 있던 데몬을 내리고 새로 띄웠다(`logs/desktop-lifecycle.jsonl` 의 `daemon_replace`, `graceful_shutdown_then_spawn`). `AO_APP_RUN_ID` 를 같은 값으로 고정해 켰을 때만 그대로 붙었다. 사람 확인은 LADO 모드 끄기로 보았다(계획 승인은 배정 루프가 실제 에이전트를 띄우려 들 수 있어 쓰지 않았다): 처음 띄운 데몬, 바꿔 띄운 데몬, 붙은 데몬에서 3/3 네이티브 확인 창이 뜨고 승인이 통했고, 서명 없는 같은 요청은 2/2 `403 LADO_PRESENCE_REQUIRED` 였다. 끝난 뒤 이 worktree 빌드의 데몬·`ao pty-host`·`ao agent-process`·Electron 프로세스는 0개, 격리 포트는 닫혀 있었다(`ps`, `ss -ltnp`).
- 사람 확인 키의 출처(이번 동기화가 만든 것이 아니다): 원본은 v0.15.8 동기화(PR #65) 때부터 앱·데몬의 토큰을 자료 폴더의 `browser-runtime.key`(0600)에서 만든다. 사람 확인 키는 그 토큰에서 나오므로, ADR 0002 가 «같은 사용자의 프로세스가 읽을 수 있다»며 버린 키 파일과 같은 처지가 됐다. 격리 데몬에서 그 파일만으로 만든 서명이 앱과 확인 창 없이 LADO 모드 끄기를 통과했다(200). 실수로 부른 `ao`·curl 은 여전히 거절된다(위의 403). 고치는 일(실행마다 새로 만드는 비밀을 stdin 으로 따로 넘기기 등)은 인증 채널의 설계라 이 동기화에 넣지 않았고, TDD §4 의 문장만 사실에 맞췄다.
