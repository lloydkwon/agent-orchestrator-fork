package session

// LADO fork (#88): workspaceGitCommand 가 git 의 사람용 메시지를 영어로
// 고정하는지 본다. 데몬이 한국어 로캘로 돌면 git 이 stderr 를 번역해
// applyConflictLine 같은 영어 판정이 빗나갔다.

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// koreanDaemonLocale 은 개발 기계의 데몬이 도는 로캘이다.
const koreanDaemonLocale = "ko_KR.UTF-8"

func TestWorkspaceGitCommandPinsEnglishMessages(t *testing.T) {
	t.Setenv("LANG", "en_US.UTF-8")
	t.Setenv("LC_CTYPE", koreanDaemonLocale)
	t.Setenv("LC_MESSAGES", koreanDaemonLocale)
	t.Setenv("LC_ALL", koreanDaemonLocale)
	t.Setenv("LANGUAGE", "ko")
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))

	cmd := workspaceGitCommand(context.Background(), dir, "rev-parse", "--git-dir")
	// Environ 은 exec 가 돌릴 때처럼 중복을 걷은 값이다(뒤 항목이 이긴다).
	env := cmd.Environ()
	want := map[string]string{
		"LC_MESSAGES": "C",
		// LC_ALL 이 정하던 문자 처리·정렬·날짜는 LANG 으로 옮겨 그대로 둔다.
		"LANG":                koreanDaemonLocale,
		"GIT_TERMINAL_PROMPT": "0",
		"GCM_INTERACTIVE":     "Never",
		// 데몬이 git 에 넘기는 다른 값은 그대로 간다.
		"GIT_CEILING_DIRECTORIES": filepath.Dir(dir),
		"LANGUAGE":                "ko",
	}
	for key, value := range want {
		got, ok := environValue(env, key)
		if !ok || got != value {
			t.Errorf("%s = %q (set %v), want %q", key, got, ok, value)
		}
	}
	// LC_ALL 은 LC_MESSAGES 를 가린다. LC_ALL 이 가리던 LC_CTYPE 도 되살리지 않는다.
	for _, key := range []string{"LC_ALL", "LC_CTYPE"} {
		if got, ok := environValue(env, key); ok {
			t.Errorf("%s = %q, want unset", key, got)
		}
	}

	// 실제 git 도 저장소 밖에서 영어로 답해야 한다. 기계에 어떤 번역이
	// 깔려 있든 같다.
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err == nil {
		t.Fatalf("git rev-parse outside a repository succeeded")
	}
	if !strings.Contains(stderr.String(), "not a git repository") {
		t.Fatalf("stderr = %q, want git's English \"not a git repository\"", stderr.String())
	}
}

func TestUntranslatedWorkspaceGitEnv(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   []string
		want []string
	}{
		{
			name: "LC_ALL moves to LANG",
			in:   []string{"HOME=/h", "LC_ALL=ko_KR.UTF-8", "LANG=en_US.UTF-8", "LC_CTYPE=C", "LC_MESSAGES=ko_KR.UTF-8", "LANGUAGE=ko", "GIT_INDEX_FILE=/i"},
			want: []string{"HOME=/h", "LANGUAGE=ko", "GIT_INDEX_FILE=/i", "LANG=ko_KR.UTF-8", "LC_MESSAGES=C"},
		},
		{
			name: "other categories are kept",
			in:   []string{"LANG=en_US.UTF-8", "LC_CTYPE=ko_KR.UTF-8", "LC_MESSAGES=ko_KR.UTF-8"},
			want: []string{"LANG=en_US.UTF-8", "LC_CTYPE=ko_KR.UTF-8", "LC_MESSAGES=C"},
		},
		{
			name: "empty LC_ALL is unset",
			in:   []string{"LC_ALL=", "LANG=ko_KR.UTF-8"},
			want: []string{"LANG=ko_KR.UTF-8", "LC_MESSAGES=C"},
		},
		{
			name: "no locale",
			in:   []string{"PATH=/bin"},
			want: []string{"PATH=/bin", "LC_MESSAGES=C"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := untranslatedWorkspaceGitEnv(tc.in); !slices.Equal(got, tc.want) {
				t.Fatalf("env = %q, want %q", got, tc.want)
			}
		})
	}
}

// useTranslatingGitLocale 은 t 의 나머지를 데몬 환경이 locale 인 상태로
// 돌린다(개발 기계의 데몬처럼). 그 로캘에서 git 이 C 로캘과 같은 문구를 내면
// (로캘이나 git 의 번역이 없으면) t 를 건너뛴다. 그런 실행은 번역된 stderr 와
// 영어 stderr 를 가르지 못한다.
func useTranslatingGitLocale(t *testing.T, locale string) {
	t.Helper()
	dir := t.TempDir()
	probe := func(env ...string) string {
		cmd := exec.Command("git", "-C", dir, "rev-parse", "--git-dir")
		cmd.Env = append(cmd.Environ(), append([]string{"GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir)}, env...)...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		_ = cmd.Run()
		return stderr.String()
	}
	english := probe("LC_ALL=C", "LANGUAGE=")
	translated := probe("LC_ALL="+locale, "LANGUAGE=")
	if translated == english {
		t.Skipf("git does not translate its messages under LC_ALL=%s on this machine (locale or git's catalog missing): %q", locale, english)
	}
	t.Setenv("LC_ALL", locale)
	// LANGUAGE 도 같은 언어로 둔다. gettext 는 로캘이 C 가 아니면 이것을 먼저 본다.
	t.Setenv("LANGUAGE", strings.SplitN(locale, "_", 2)[0])
}

// environValue 는 exec 처럼 환경 목록에서 key 의 마지막 값을 읽는다.
func environValue(env []string, key string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		if name, value, ok := strings.Cut(env[i], "="); ok && name == key {
			return value, true
		}
	}
	return "", false
}
