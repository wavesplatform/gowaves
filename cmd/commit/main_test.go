package main

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/bls"
)

func TestBuildTransaction(t *testing.T) {
	sk, _, skErr := crypto.GenerateKeyPair([]byte("commit test"))
	require.NoError(t, skErr)
	for _, bind := range []bool{false, true} {
		t.Run(fmt.Sprintf("bind-pop-to-sender=%t", bind), func(t *testing.T) {
			args := []string{"commit", "-height", "3001", "-private-key", sk.String()}
			if bind {
				args = append(args, "-bind-pop-to-sender")
			}
			cfg := config{}
			require.NoError(t, cfg.parse(args))
			assert.Equal(t, bind, cfg.bindPoPToSender)

			tx, err := buildTransaction(cfg)
			require.NoError(t, err)
			assert.Equal(t, cfg.pk, tx.SenderPK)
			assert.Equal(t, uint32(3001), tx.GenerationPeriodStart)

			ok, err := bls.VerifyPoP(tx.EndorserPublicKey, tx.GenerationPeriodStart, &tx.SenderPK,
				tx.CommitmentSignature)
			require.NoError(t, err)
			assert.Equal(t, bind, ok, "sender-bound proof")
			ok, err = bls.VerifyPoP(tx.EndorserPublicKey, tx.GenerationPeriodStart, nil, tx.CommitmentSignature)
			require.NoError(t, err)
			assert.Equal(t, !bind, ok, "unbound proof")
		})
	}
}
