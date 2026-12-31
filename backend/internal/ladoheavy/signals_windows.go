//go:build windows

package ladoheavy

import "os"

// passedSignals are the signals Run catches. On Windows a console's Ctrl+C
// and Ctrl+Break reach every process attached to it, the command included,
// so Run only keeps them from ending itself before the command does.
var passedSignals = []os.Signal{os.Interrupt}

func passSignal(*os.Process, os.Signal) {}
