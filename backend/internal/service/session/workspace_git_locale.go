package session

import "strings"

// LADO fork (#88): 이 패키지는 git 의 사람용 메시지(stderr)를 영어 문구로
// 읽어 판단한다(applyConflictLine 의 git apply 충돌 경로,
// classifyWorkspaceGitError 의 잠금 표시어). 데몬이 LC_ALL=ko_KR.UTF-8 로
// 돌면 git 이 그 문구를 번역해 충돌 경로가 비었다. 그래서
// workspaceGitCommand 는 데몬 로캘과 관계없이 메시지만 영어로 돌린다.
// 데몬 전체의 로캘은 바꾸지 않는다.
//
// untranslatedWorkspaceGitEnv 는 gitworktree 의 untranslatedGitEnv 와 같은
// 규칙이다. 서비스는 worktree 어댑터를 import 하지 않아 여기 따로 둔다.
//
//   - 메시지 범주만 LC_MESSAGES=C 로 바꾼다. 로캘이 C 이면 gettext 는
//     LANGUAGE 도 보지 않는다(glibc 에서 LANGUAGE=ko 로 확인했다).
//   - LC_ALL 이 있으면 LC_MESSAGES 가 무시되므로 LC_ALL 을 지우고 그 값을
//     LANG 으로 옮긴다. LC_ALL 이 가리던 다른 LC_* 값도 함께 뺀다. 그래서
//     문자 처리(LC_CTYPE)·정렬·날짜는 데몬 값 그대로이고, 경로·내용을
//     UTF-8 로 다루는 동작도 바뀌지 않는다.
//   - C 로캘은 리눅스·macOS·Windows 어디에나 있어 플랫폼마다 고를 로캘이
//     없다. C.UTF-8 처럼 macOS 에 없을 수 있는 이름을 쓰지 않는다.
func untranslatedWorkspaceGitEnv(environ []string) []string {
	all := ""
	for _, kv := range environ {
		if val, ok := strings.CutPrefix(kv, "LC_ALL="); ok {
			all = val
		}
	}
	out := make([]string, 0, len(environ)+2)
	for _, kv := range environ {
		key, _, _ := strings.Cut(kv, "=")
		switch {
		case key == "LC_ALL" || key == "LC_MESSAGES":
		case all != "" && (key == "LANG" || strings.HasPrefix(key, "LC_")):
		default:
			out = append(out, kv)
		}
	}
	if all != "" {
		out = append(out, "LANG="+all)
	}
	return append(out, "LC_MESSAGES=C")
}
