package clients

import (
	"sync"
	"testing"
)

// Both calls the given functions concurrently, one for the Go node and one for the Scala node, and returns
// their results. It must be called from the goroutine of the test.
//
// The functions are allowed to fail the test with FailNow, e.g. by require: a function that does so ends only
// its own goroutine, so Both notices that the function did not return and stops the test from the goroutine of
// the test. Both always waits for both functions, so they must not block forever: requests to the nodes have to
// be limited by a timeout.
func Both[T any](t testing.TB, goF, scalaF func() T) (T, T) {
	t.Helper()
	var (
		goRes, scalaRes T
		goOK, scalaOK   bool
		wg              sync.WaitGroup
	)
	wg.Go(func() {
		goRes = goF()
		goOK = true
	})
	wg.Go(func() {
		scalaRes = scalaF()
		scalaOK = true
	})
	wg.Wait()
	if !goOK {
		t.Errorf("Request to %s node was aborted", NodeGo.String())
	}
	if !scalaOK {
		t.Errorf("Request to %s node was aborted", NodeScala.String())
	}
	if !goOK || !scalaOK {
		t.FailNow()
	}
	return goRes, scalaRes
}
