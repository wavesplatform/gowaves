package config

import (
	"context"
	"time"

	"github.com/ccoveille/go-safecast/v2"
)

const defaultBlockGenerationTimeout = 30 * time.Second

type WaitParams struct {
	Ctx     context.Context
	Timeout time.Duration
}

// DefaultWaitParams returns the default parameters of waiting bound to the given context, usually the context
// of the suite, so the waiting is aborted when the suite is.
func DefaultWaitParams(ctx context.Context) *WaitParams {
	return &WaitParams{
		Ctx:     ctx,
		Timeout: defaultBlockGenerationTimeout,
	}
}

// NewWaitParams returns the parameters of waiting bound to the given context, unless the options override it.
func NewWaitParams(ctx context.Context, opts ...WaitOption) *WaitParams {
	params := DefaultWaitParams(ctx)
	for _, opt := range opts {
		opt(params)
	}
	return params
}

// WaitOption is a functional option type that allows to set additional parameters of waiting operations.
type WaitOption func(*WaitParams)

// WaitWithContext sets the context for waiting operations.
func WaitWithContext(ctx context.Context) WaitOption {
	return func(params *WaitParams) {
		params.Ctx = ctx
	}
}

// WaitWithTimeout sets the timeout for waiting operations.
func WaitWithTimeout(timeout time.Duration) WaitOption {
	return func(params *WaitParams) {
		if timeout <= 0 {
			timeout = defaultBlockGenerationTimeout
		} else {
			params.Timeout = timeout
		}
	}
}

// WaitWithTimeoutInBlocks sets the timeout for waiting operations based on the number of blocks to wait for.
func WaitWithTimeoutInBlocks(blocks uint64) WaitOption {
	return func(params *WaitParams) {
		n, err := safecast.Convert[int64](blocks)
		if err != nil {
			panic("invalid number of blocks: " + err.Error())
		}
		if n <= 0 {
			params.Timeout = defaultBlockGenerationTimeout
		} else {
			params.Timeout = time.Duration(n) * defaultBlockGenerationTimeout
		}
	}
}
