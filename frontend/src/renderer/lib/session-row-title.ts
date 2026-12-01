import { STANDALONE_WORKSPACE_ID, type WorkspaceSession } from "../types/workspace";

/**
 * LADO fork: 사이드바 세션 행이 보이는 제목 — 이슈에 묶인 행은 이슈 번호(`#N`)가 맨 앞에 온다(#52).
 *
 * 화면에서만 꾸민다. 저장된 이름(`displayName`)과 `session.title` 은 그대로라, 이 변경 전에 뜬 세션도
 * 다음 목록 갱신 때 번호가 보이고, 이름 바꾸기 편집 칸에는 번호 없는 원래 제목이 들어간다.
 */

/**
 * 번호를 이름 안에 넣는 역할 낱말. 백엔드 `ladotask/planworker.go` 의 `planWorkerName` 이 계획 워커를
 * `계획 #N 제목`, `startCritic` 이 같은 함수로 검수 워커를 `검수 #N 제목`이라 이름 짓는다(이슈 제목이 비면 `계획 #N`·`검수 #N`).
 * 검수 세션은 이슈 본문이 검수자의 프롬프트에 들어가지 않도록 issueId 없이 뜨므로, 그 번호는 제목에만 있다.
 * 이 목록에 있는 낱말만 번호를 앞으로 옮긴다. «Fix #51 …» 같은 이슈 제목 자체의 번호는 옮기지 않는다.
 */
const ISSUE_ROLE_WORDS = ["계획", "검수"] as const;

/** 역할 낱말 + 공백 + `#번호`, 그 뒤는 공백이나 끝. */
const ROLE_PREFIX = new RegExp(`^(${ISSUE_ROLE_WORDS.join("|")}) #([1-9]\\d*)(?=\\s|$)`);

/**
 * LADO 가 세션에 넣는 issueId(`domain.LadoIssueRef`)의 꼴: `github:owner/repo#N`, `gitlab:group/project#N`,
 * 자체 호스트 GitLab 은 `gitlab:group/project#N@host`. 손으로 만든 세션의 접두 없는 글이나
 * `github:4479` 같은 값은 맞지 않아 번호가 없는 것으로 본다.
 */
const ISSUE_REF = /^(?:github|gitlab):[^\s#@]+#([1-9]\d*)(?:@[^\s#@]+)?$/;

type RowTitleSession = Pick<WorkspaceSession, "title" | "issueId" | "workspaceId">;

function issueNumber(issueId: string | undefined): string | undefined {
	return issueId ? ISSUE_REF.exec(issueId)?.[1] : undefined;
}

/** `#N` 으로 시작하고 그 뒤에 숫자가 오지 않는다(`#51:`·`#51,` 는 맞고 `#510` 은 아니다). */
function startsWithNumber(title: string, number: string): boolean {
	const prefix = `#${number}`;
	return title.startsWith(prefix) && !/\d/.test(title.charAt(prefix.length));
}

/** `계획 #N 제목` → `#N 계획 제목`. 역할 낱말 제목이 아니거나 `want` 와 번호가 다르면 undefined. */
function moveRoleNumber(title: string, want?: string): string | undefined {
	const match = ROLE_PREFIX.exec(title);
	if (!match) return undefined;
	const [whole, role, number] = match;
	if (want !== undefined && number !== want) return undefined;
	return `#${number} ${role}${title.slice(whole.length)}`;
}

export function sessionRowTitle(session: RowTitleSession): string {
	const { title, issueId, workspaceId } = session;
	// displayName 없는 intake 세션은 제목이 issueId 그대로라 번호가 이미 들어 있다.
	if (issueId !== undefined && title === issueId) return title;
	const number = issueNumber(issueId);
	if (number !== undefined) {
		if (startsWithNumber(title, number)) return title;
		return moveRoleNumber(title, number) ?? `#${number} ${title}`;
	}
	// 스크래치패드 세션은 LADO 가 띄우지 않으므로 손으로 붙인 이름을 그대로 둔다.
	if (workspaceId === STANDALONE_WORKSPACE_ID) return title;
	return moveRoleNumber(title) ?? title;
}
