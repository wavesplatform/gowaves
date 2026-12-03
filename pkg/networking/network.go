package networking

import (
	"context"
	"io"
)

const Namespace = "NET"

type Network struct {
	tp *timerPool
}

func NewNetwork() *Network {
	return &Network{
		tp: newTimerPool(),
	}
}

func (n *Network) NewSession(ctx context.Context, conn io.ReadWriteCloser, conf *Config) (*Session, error) {
	return newSession(ctx, conf, conn, n.tp)
}
