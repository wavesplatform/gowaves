package clients

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingTB records the failure instead of failing the real test.
type recordingTB struct {
	testing.TB
	failedNow bool
	errors    int
}

func (r *recordingTB) Helper()               {}
func (r *recordingTB) Errorf(string, ...any) { r.errors++ }
func (r *recordingTB) FailNow()              { r.failedNow = true }
func (r *recordingTB) Fatalf(string, ...any) { r.failedNow = true }
func (r *recordingTB) Logf(string, ...any)   {}
func (r *recordingTB) Name() string          { return "recording" }
func (r *recordingTB) Failed() bool          { return r.failedNow || r.errors > 0 }
func (r *recordingTB) Cleanup(func())        {}
func (r *recordingTB) Fatal(...any)          { r.failedNow = true }
func (r *recordingTB) Error(...any)          { r.errors++ }
func (r *recordingTB) Log(...any)            {}
func (r *recordingTB) Skipf(string, ...any)  {}
func (r *recordingTB) Setenv(string, string) {}
func (r *recordingTB) TempDir() string       { return "" }

func TestBoth(t *testing.T) {
	t.Run("results of both functions are returned", func(t *testing.T) {
		g, s := Both(t, func() int { return 1 }, func() int { return 2 })
		assert.Equal(t, 1, g)
		assert.Equal(t, 2, s)
	})
	// A function that fails the test with FailNow ends its goroutine without returning. Both must not hang on it,
	// it must stop the test from the calling goroutine.
	for name, test := range map[string]struct {
		goF, scalaF func() int
		errors      int
	}{
		"go function does not return":    {func() int { runtime.Goexit(); return 1 }, func() int { return 2 }, 1},
		"scala function does not return": {func() int { return 1 }, func() int { runtime.Goexit(); return 2 }, 1},
		"both functions do not return": {
			func() int { runtime.Goexit(); return 1 }, func() int { runtime.Goexit(); return 2 }, 2,
		},
	} {
		t.Run(name, func(t *testing.T) {
			tb := &recordingTB{TB: t}
			Both(tb, test.goF, test.scalaF)
			require.True(t, tb.failedNow)
			assert.Equal(t, test.errors, tb.errors)
		})
	}
}
