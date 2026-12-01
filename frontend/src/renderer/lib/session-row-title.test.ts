import { describe, expect, it } from "vitest";
import { STANDALONE_WORKSPACE_ID } from "../types/workspace";
import { sessionRowTitle } from "./session-row-title";

const PROJECT = "proj-1";
const GITHUB_51 = "github:lloydkwon/agent-orchestrator-fork#51";

const row = (title: string, issueId?: string, workspaceId: string = PROJECT) => sessionRowTitle({ title, issueId, workspaceId });

describe("sessionRowTitle", () => {
	describe("이슈 번호를 맨 앞에 붙인다", () => {
		it("GitHub issueId 의 번호를 구현 워커 제목 앞에 붙인다", () => {
			expect(sessionRowTitle({ title: "LADO: 확인 창이 뜰 때", issueId: GITHUB_51, workspaceId: "p" })).toBe("#51 LADO: 확인 창이 뜰 때");
		});

		it("GitLab issueId 와 자체 호스트 GitLab issueId 의 번호도 붙인다", () => {
			expect(row("[rasfloor] 발주처 2차 회신", "gitlab:si/water_ai#41")).toBe("#41 [rasfloor] 발주처 2차 회신");
			expect(row("[rasfloor] 발주처 2차 회신", "gitlab:si/water_ai#41@gitlab.example.com")).toBe("#41 [rasfloor] 발주처 2차 회신");
		});

		it("하위 그룹이 있는 GitLab 경로도 알아본다", () => {
			expect(row("배포 스크립트", "gitlab:group/sub/project#7")).toBe("#7 배포 스크립트");
		});

		it("부분·통합·충돌 해결 워커 제목에도 일반 규칙으로 붙인다", () => {
			expect(row("[ui] 사이드바 번호", "github:o/r#52")).toBe("#52 [ui] 사이드바 번호");
			expect(row("[integration] 사이드바 번호", "github:o/r#52")).toBe("#52 [integration] 사이드바 번호");
			expect(row("[resolve] 사이드바 번호", "github:o/r#52")).toBe("#52 [resolve] 사이드바 번호");
		});

		it("이슈 제목 자체에 다른 #번호가 있어도 앞에 붙이기만 한다", () => {
			expect(row("Fix #12 regression", GITHUB_51)).toBe("#51 Fix #12 regression");
		});
	});

	describe("계획·검수 행은 번호를 역할 낱말 앞으로 옮긴다", () => {
		it("issueId 가 있는 계획 행", () => {
			expect(row("계획 #51 제목", GITHUB_51)).toBe("#51 계획 제목");
		});

		it("제목이 빈 이슈의 계획 행", () => {
			expect(row("계획 #51", GITHUB_51)).toBe("#51 계획");
		});

		it("issueId 가 있는 검수 행", () => {
			expect(row("검수 #51 제목", GITHUB_51)).toBe("#51 검수 제목");
		});

		it("issueId 없는 프로젝트 검수 행은 제목의 번호를 쓴다", () => {
			expect(row("검수 #18 제목", undefined)).toBe("#18 검수 제목");
			expect(row("계획 #18", undefined)).toBe("#18 계획");
		});

		it("issueId 의 번호와 제목의 번호가 다르면 옮기지 않고 issueId 의 번호를 붙인다", () => {
			expect(row("계획 #52 제목", GITHUB_51)).toBe("#51 계획 #52 제목");
		});

		it("역할 낱말 뒤의 번호가 다른 글자와 붙어 있으면 옮기지 않는다", () => {
			expect(row("계획 #51x 회의", undefined)).toBe("계획 #51x 회의");
			expect(row("계획 #51x 회의", GITHUB_51)).toBe("#51 계획 #51x 회의");
		});
	});

	describe("번호를 두 번 붙이지 않는다", () => {
		it.each(["#51 제목", "#51", "#51: 제목", "#51, 제목"])("이미 %s 처럼 같은 번호로 시작하면 그대로 둔다", (title) => {
			expect(row(title, GITHUB_51)).toBe(title);
		});

		it("#510 처럼 다른 번호로 시작하면 번호를 붙인다", () => {
			expect(row("#510 x", GITHUB_51)).toBe("#51 #510 x");
		});
	});

	describe("바꾸지 않는 경우", () => {
		it("issueId 가 없고 역할 낱말로 시작하지 않으면 그대로 둔다", () => {
			expect(row("fix login", undefined)).toBe("fix login");
			expect(row("#51 제목", undefined)).toBe("#51 제목");
		});

		it("꼴이 다른 issueId 는 없는 것으로 본다", () => {
			expect(row("결제 화면", "github:4479")).toBe("결제 화면");
			expect(row("결제 화면", "github:INT-17")).toBe("결제 화면");
			expect(row("결제 화면", "INT-17")).toBe("결제 화면");
			expect(row("결제 화면", "lloydkwon/agent-orchestrator-fork#51")).toBe("결제 화면");
			expect(row("결제 화면", "jira:PROJ#51")).toBe("결제 화면");
			expect(row("결제 화면", "github:o/r#0")).toBe("결제 화면");
			expect(row("결제 화면", "github:o/r#051")).toBe("결제 화면");
			expect(row("결제 화면", "github:o r#51")).toBe("결제 화면");
		});

		it("title 이 issueId 와 같으면(displayName 없는 intake 세션) 그대로 둔다", () => {
			expect(row(GITHUB_51, GITHUB_51)).toBe(GITHUB_51);
		});

		it("스크래치패드 세션은 issueId 가 없으면 역할 낱말 제목도 그대로 둔다", () => {
			expect(row("계획 #3 x", undefined, STANDALONE_WORKSPACE_ID)).toBe("계획 #3 x");
		});

		it("꼴이 다른 issueId 의 프로젝트 세션은 역할 낱말 제목의 번호를 쓴다", () => {
			expect(row("검수 #18 제목", "github:4479")).toBe("#18 검수 제목");
		});

		it("역할 낱말 목록에 없는 낱말 뒤의 번호는 옮기지 않는다", () => {
			expect(row("리뷰 #18 제목", undefined)).toBe("리뷰 #18 제목");
			expect(row("계획서 #18 제목", undefined)).toBe("계획서 #18 제목");
		});
	});
});
