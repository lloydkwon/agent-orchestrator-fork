//go:build !linux

package ladoreap

import "context"

// DefaultProcesses does nothing outside Linux: Windows ends a worker's
// processes through its job object, and macOS has no owner check sure
// enough to signal on (decision 11 of the plan for issue #249).
func DefaultProcesses() ProcessSource { return noProcs{} }

type noProcs struct{}

func (noProcs) Supported() bool { return false }

func (noProcs) Scan(context.Context) ([]Proc, error) { return nil, ErrUnsupported }

func (noProcs) Signal(Target, Signal) error { return ErrUnsupported }
