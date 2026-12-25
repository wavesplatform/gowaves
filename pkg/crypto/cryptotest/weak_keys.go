// Package cryptotest contains helpers for tests that need special signatures. Use it only in tests.
package cryptotest

import (
	"encoding/binary"
	"testing"

	edwards "filippo.io/edwards25519"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
)

// ForgeWeakKeySignature makes a signature for a weak public key without any secret key.
// The order of the public key point A is at most 8, so for R = s*B the verification equation R = s*B - k*A
// holds as soon as the hash k is a multiple of that order, which takes at most 8 attempts on average.
func ForgeWeakKeySignature(tb testing.TB, pk crypto.PublicKey, data []byte) crypto.Signature {
	tb.Helper()
	const (
		maxAttempts = 1000
		seedSize    = 64
		pointSize   = 32
	)
	for i := uint64(1); i <= maxAttempts; i++ {
		var seed [seedSize]byte
		binary.LittleEndian.PutUint64(seed[:], i)
		s, err := edwards.NewScalar().SetUniformBytes(seed[:])
		require.NoError(tb, err)
		var sig crypto.Signature
		copy(sig[:pointSize], new(edwards.Point).ScalarBaseMult(s).Bytes())
		copy(sig[pointSize:], s.Bytes())
		if crypto.Verify(pk, sig, data) {
			return sig
		}
	}
	require.FailNow(tb, "failed to forge a signature", "public key %s", pk)
	return crypto.Signature{}
}
