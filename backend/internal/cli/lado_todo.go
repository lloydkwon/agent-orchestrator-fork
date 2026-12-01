package cli

// LADO fork: `ao lado todo`, which prints what a project's LADO work needs
// from the developer now, what runs and what completed lately
// (agent-orchestrator-fork#46). The orchestrator and its workers read it
// before they tell the developer that something waits, runs or merged.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"golang.org/x/text/width"
)

// ladoAttentionItem mirrors controllers.LadoAttentionItemResponse.
type ladoAttentionItem struct {
	Kind   string `json:"kind"`
	Label  string `json:"label"`
	TaskID string `json:"taskId"`
	Issue  struct {
		Ref    string `json:"ref"`
		Number int    `json:"number"`
		Title  string `json:"title"`
		URL    string `json:"url"`
	} `json:"issue"`
	PRs []struct {
		Number int    `json:"number"`
		URL    string `json:"url"`
	} `json:"prs"`
	State          string     `json:"state"`
	Reason         string     `json:"reason"`
	ReasonText     string     `json:"reasonText"`
	Since          *time.Time `json:"since"`
	Action         string     `json:"action"`
	ActionText     string     `json:"actionText"`
	SessionID      string     `json:"sessionId"`
	RevisionNumber int        `json:"revisionNumber"`
	Parts          *struct {
		Total  int `json:"total"`
		Merged int `json:"merged"`
	} `json:"parts"`
	NoCIResult bool `json:"noCiResult"`
}

// ladoAttention mirrors controllers.LadoAttentionResponse.
type ladoAttention struct {
	ProjectID  string              `json:"projectId"`
	ComputedAt time.Time           `json:"computedAt"`
	Archived   bool                `json:"archived"`
	LadoMode   bool                `json:"ladoMode"`
	Human      []ladoAttentionItem `json:"human"`
	InProgress []ladoAttentionItem `json:"inProgress"`
	Recent     []ladoAttentionItem `json:"recent"`
	Lanes      struct {
		Plan       int `json:"plan"`
		PlanReview int `json:"planReview"`
		Queued     int `json:"queued"`
		Board      int `json:"board"`
	} `json:"lanes"`
	StatusLine string `json:"statusLine"`
}

// ladoTodoTitleRunes is how much of an issue's title the table shows.
const ladoTodoTitleRunes = 40

func newLadoTodoCommand(ctx *commandContext) *cobra.Command {
	var project string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "todo",
		Short: "Show what a project's LADO work needs from the developer now, what runs and what completed lately",
		Long: "Show what a project's LADO work needs from the developer now: plans and integrations to approve, " +
			"approved PRs that are not merged, workers waiting for an answer, relays waiting for the developer's Send, " +
			"conflicts, blocked and failed tasks; then what runs (plans being written or waiting for a slot, queued runs, " +
			"running parts, verification, integration) and what merged in the last 24 hours. LADO computes it at call " +
			"time with the desktop app's board rules, so run it, or read the «LADO 현황» line of the notice you just got, " +
			"before you tell the developer that something waits, runs, merged or that nothing is left to do. " +
			"The project defaults to AO_PROJECT_ID, the current session's project, or the current registered repository.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			projectID, err := ladoTodoProject(cmd, ctx, project)
			if err != nil {
				return err
			}
			var raw json.RawMessage
			if err := ctx.getJSON(cmd.Context(), "lado/projects/"+url.PathEscape(projectID)+"/attention", &raw); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), raw)
			}
			var res ladoAttention
			if err := json.Unmarshal(raw, &res); err != nil {
				return fmt.Errorf("decode the project's LADO work: %w", err)
			}
			return writeLadoAttention(cmd.OutOrStdout(), res, time.Local)
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "Project id (default: AO_PROJECT_ID, current session, or current registered repo)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output the daemon's answer as JSON")
	return cmd
}

// ladoTodoProject is the project to show: the flag, then AO_PROJECT_ID, both
// as given so an archived project still answers, then the session's or the
// working directory's project.
func ladoTodoProject(cmd *cobra.Command, ctx *commandContext, explicit string) (string, error) {
	if id := strings.TrimSpace(explicit); id != "" {
		return id, nil
	}
	if id := strings.TrimSpace(os.Getenv("AO_PROJECT_ID")); id != "" {
		return id, nil
	}
	project, err := ctx.resolveSpawnProject(cmd.Context(), "")
	if err != nil {
		return "", err
	}
	return project.ID, nil
}

// writeLadoAttention prints the status line, then a table for each list, its
// times in loc.
func writeLadoAttention(out io.Writer, res ladoAttention, loc *time.Location) error {
	var b strings.Builder
	b.WriteString(res.StatusLine + "\n")
	fmt.Fprintf(&b, "프로젝트 %s · 계산 시각 %s\n", res.ProjectID, res.ComputedAt.In(loc).Format("2006-01-02 15:04:05 MST"))
	if res.Archived {
		b.WriteString("보관된 프로젝트라 LADO 작업이 없습니다.\n")
		_, err := io.WriteString(out, b.String())
		return err
	}
	if !res.LadoMode {
		b.WriteString("이 프로젝트는 LADO 모드가 꺼져 있습니다. 아래는 LADO 작업이 남긴 상태입니다.\n")
	}
	sections := []struct {
		title  string
		items  []ladoAttentionItem
		action bool
	}{
		{"사람이 할 일", res.Human, true},
		{"진행 중", res.InProgress, false},
		{"24시간 안에 완료", res.Recent, false},
	}
	for _, section := range sections {
		fmt.Fprintf(&b, "\n%s %d건\n", section.title, len(section.items))
		if len(section.items) == 0 {
			continue
		}
		headers := []string{"종류", "이슈", "PR/MR", "제목", "사유", "시각"}
		if section.action {
			headers = append(headers, "할 일")
		}
		rows := make([][]string, 0, len(section.items))
		for _, item := range section.items {
			row := []string{item.Label, ladoTodoIssue(item), ladoTodoPRs(item), ladoTodoTitle(item.Issue.Title), ladoTodoDetail(item), ladoTodoTime(item.Since, loc)}
			if section.action {
				row = append(row, item.ActionText)
			}
			rows = append(rows, row)
		}
		writeLadoTable(&b, headers, rows)
	}
	fmt.Fprintf(&b, "\n칸반: 계획 %d · 계획 검토 %d · 대기 %d · 세션 카드 %d\n",
		res.Lanes.Plan, res.Lanes.PlanReview, res.Lanes.Queued, res.Lanes.Board)
	_, err := io.WriteString(out, b.String())
	return err
}

// ladoTodoIssue and ladoTodoPRs name the issue "이슈 #N", a pull request
// "PR #N" and a GitLab merge request "MR !N", as LADO's notices do, never a
// bare "#N" the orchestrator could pass on (agent-orchestrator-fork#47).
func ladoTodoIssue(item ladoAttentionItem) string {
	if item.Issue.Number > 0 {
		return "이슈 #" + strconv.Itoa(item.Issue.Number)
	}
	return item.TaskID
}

func ladoTodoPRs(item ladoAttentionItem) string {
	if len(item.PRs) == 0 {
		return "-"
	}
	numbers := make([]string, 0, len(item.PRs))
	for _, pr := range item.PRs {
		name := "PR #"
		if strings.Contains(pr.URL, "/merge_requests/") {
			name = "MR !"
		}
		numbers = append(numbers, name+strconv.Itoa(pr.Number))
	}
	return strings.Join(numbers, ", ")
}

func ladoTodoTitle(title string) string {
	title = strings.Join(strings.Fields(title), " ")
	if utf8.RuneCountInString(title) > ladoTodoTitleRunes {
		return string([]rune(title)[:ladoTodoTitleRunes-1]) + "…"
	}
	return title
}

// ladoTodoDetail is the item's reason with what else it carries: the plan
// revision, the parts, a missing CI result, the session.
func ladoTodoDetail(item ladoAttentionItem) string {
	var parts []string
	if item.ReasonText != "" {
		parts = append(parts, item.ReasonText)
	}
	if item.RevisionNumber > 0 {
		parts = append(parts, fmt.Sprintf("리비전 %d", item.RevisionNumber))
	}
	if item.Parts != nil && item.Parts.Total > 0 {
		parts = append(parts, fmt.Sprintf("파트 %d개 중 %d개 병합", item.Parts.Total, item.Parts.Merged))
	}
	if item.NoCIResult {
		parts = append(parts, "CI 결과 없음")
	}
	if item.SessionID != "" {
		parts = append(parts, "세션 "+item.SessionID)
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " · ")
}

func ladoTodoTime(at *time.Time, loc *time.Location) string {
	if at == nil || at.IsZero() {
		return "-"
	}
	return at.In(loc).Format("01-02 15:04")
}

// writeLadoTable writes rows under headers in columns two cells apart,
// padding by the width a terminal gives each character, so Korean lines up.
func writeLadoTable(b *strings.Builder, headers []string, rows [][]string) {
	widths := make([]int, len(headers))
	for _, row := range append([][]string{headers}, rows...) {
		for i, cell := range row {
			widths[i] = max(widths[i], ladoCellWidth(cell))
		}
	}
	for _, row := range append([][]string{headers}, rows...) {
		b.WriteString("  ")
		for i, cell := range row {
			b.WriteString(cell)
			if i < len(row)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-ladoCellWidth(cell)+2))
			}
		}
		b.WriteString("\n")
	}
}

// ladoCellWidth is how many terminal columns s takes: two for a wide
// character such as Hangul, one for the rest.
func ladoCellWidth(s string) int {
	n := 0
	for _, r := range s {
		switch width.LookupRune(r).Kind() {
		case width.EastAsianWide, width.EastAsianFullwidth:
			n += 2
		default:
			n++
		}
	}
	return n
}
