package fixtures

import (
	"context"
	"errors"
	"testing"
	"time"

	d "github.com/wavesplatform/gowaves/itests/docker"
)

// suiteTimeout limits the duration of a suite. The longest suites take about 5 minutes, so the timeout is hit
// only by a suite that is stuck, and it frees the slot of parallel execution taken by such suite.
const suiteTimeout = 15 * time.Minute

var errSuiteTimeout = errors.New("suite timeout exceeded")

// newSuiteContext creates the context of a suite, it is done when the test is finished, the suite timeout is
// exceeded or the suite is aborted with the returned abort function, e.g. because of a dead container.
// The reason is available with [context.Cause]. The returned cancel function releases the context.
func newSuiteContext(t *testing.T) (context.Context, context.CancelCauseFunc, context.CancelFunc) {
	timeoutCtx, cancelTimeout := context.WithTimeoutCause(t.Context(), suiteTimeout, errSuiteTimeout)
	ctx, abort := context.WithCancelCause(timeoutCtx)
	cancel := func() {
		abort(nil)
		cancelTimeout()
	}
	return ctx, abort, cancel
}

// abortCause returns the reason why the suite cannot continue, nil if the suite is running normally. The suite
// is aborted through its context or by a dead container: the containers are checked directly, because the watcher
// of the containers can be late with the abort.
func abortCause(ctx context.Context, docker *d.Docker) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return docker.CheckNodes(ctx)
}
