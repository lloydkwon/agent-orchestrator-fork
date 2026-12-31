//go:build linux

package ladoheavy

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// assertChildEnds checks that the child of a killed wrapper ends within five
// seconds: gone, or a zombie waiting for its new parent to reap it.
func assertChildEnds(t *testing.T, pid int) {
	t.Helper()
	waitFor(t, 5*time.Second, "the killed wrapper's child to end", func() bool {
		data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			return true
		}
		// The state follows the command name, which ends with ")".
		rest := string(data[strings.LastIndexByte(string(data), ')')+1:])
		state := strings.Fields(rest)
		return len(state) > 0 && (state[0] == "Z" || state[0] == "X")
	})
}

// Pdeathsig fires when the thread that started the child ends. Go ends a
// thread whenever a goroutine that locked it returns, so goroutines doing
// that around Run must not take the child down with a thread Run's start
// happened to use.
func TestLadoRunChildSurvivesThreadChurn(t *testing.T) {
	t.Parallel()
	logPath := filepath.Join(t.TempDir(), "log")
	stop := make(chan struct{})
	var churn sync.WaitGroup
	for range 4 {
		churn.Add(1)
		go func() {
			defer churn.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				done := make(chan struct{})
				go func() {
					runtime.LockOSThread()
					// Returning while locked ends the thread.
					runtime.Gosched()
					close(done)
				}()
				<-done
				time.Sleep(time.Millisecond)
			}
		}()
	}
	defer func() {
		close(stop)
		churn.Wait()
	}()

	script := "sleep 30 && echo end long >> '" + logPath + "'"
	code, err := Run(context.Background(), Request{DataDir: t.TempDir(), Argv: []string{"sh", "-c", script}})
	if err != nil || code != 0 {
		t.Fatalf("Run = %d, %v; want the 30s child to finish with 0", code, err)
	}
	if !logHas(t, logPath, "end long") {
		t.Fatal("the child did not reach its end")
	}
}
