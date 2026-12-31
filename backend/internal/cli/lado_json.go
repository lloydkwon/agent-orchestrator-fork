package cli

import "maps"

// LADO fork: the fork's commands under upstream's --json rule (#108). The ones
// that print the daemon's answer bind the root flag (bindJSON); these do not
// take it.
const (
	ladoJSONRefusedReceipt = "it hands LADO a session's work and prints one line saying whether LADO took it"
	ladoJSONRefusedScreen  = "it draws a screen in this terminal"
)

var ladoJSONRefused = map[string]string{
	"ao attach":                       ladoJSONRefusedScreen,
	"ao board":                        ladoJSONRefusedScreen,
	"ao update":                       "this fork's own job updates the install, so it never runs",
	"ao lado heavy":                   "it passes every argument to the command it runs in a turn",
	"ao lado plan submit":             ladoJSONRefusedReceipt,
	"ao lado plan critique submit":    ladoJSONRefusedReceipt,
	"ao lado knowledge write":         ladoJSONRefusedReceipt,
	"ao lado knowledge archive":       ladoJSONRefusedReceipt,
	"ao lado knowledge merge":         ladoJSONRefusedReceipt,
	"ao lado knowledge restore":       ladoJSONRefusedReceipt,
	"ao lado knowledge confirm":       ladoJSONRefusedReceipt,
	"ao lado knowledge garden-report": ladoJSONRefusedReceipt,
}

// withLadoJSONRefused is upstream's list with the fork's entries.
func withLadoJSONRefused(upstream map[string]string) map[string]string {
	refused := maps.Clone(upstream)
	maps.Copy(refused, ladoJSONRefused)
	return refused
}
