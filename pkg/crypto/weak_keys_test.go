package crypto_test

import (
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/cryptotest"
)

// weakPublicKeysHex returns all weak public keys, the same as in the Scala test
// "Weak public keys are detected correctly" of AccountSpecification.
func weakPublicKeysHex() []string {
	return []string{
		"0000000000000000000000000000000000000000000000000000000000000000",
		"0000000000000000000000000000000000000000000000000000000000000080",
		"0100000000000000000000000000000000000000000000000000000000000000",
		"0100000000000000000000000000000000000000000000000000000000000080",
		"5f9c95bca3508c24b1d0b1559c83ef5b04445cc4581c8e86d8224eddd09f1157",
		"5f9c95bca3508c24b1d0b1559c83ef5b04445cc4581c8e86d8224eddd09f11d7",
		"e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b800",
		"e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b880",
		"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
		"edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
		"eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
	}
}

func publicKeyFromHex(t *testing.T, s string) crypto.PublicKey {
	t.Helper()
	b, err := hex.DecodeString(s)
	require.NoError(t, err)
	require.Len(t, b, crypto.PublicKeySize)
	pk, err := crypto.NewPublicKeyFromBytes(b)
	require.NoError(t, err)
	return pk
}

func TestIsWeakPublicKeyDetectsWeakKeys(t *testing.T) {
	for _, s := range weakPublicKeysHex() {
		t.Run(s, func(t *testing.T) {
			pk := publicKeyFromHex(t, s)
			assert.True(t, crypto.IsWeakPublicKey(pk))
			assert.Equal(t, s, hex.EncodeToString(pk[:]), "the key must not be changed by the check")
		})
	}
}

func TestIsWeakPublicKeyPassesStrongKeys(t *testing.T) {
	for _, s := range []string{
		"0000000000000000000000000000000000000000000000000000000000000100",
		"0000000000000000000000000000000000000000000000000000000000000001",
		"0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20",
		"e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b801",
		"0400000000000000000000000000000000000000000000000000000000000000",
		"ffffffff00000000ffffffff00000000ffffffff00000000ffffffff00000000",
		"ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff03",
		"fffffffbfffffbffffdfffffdffffffffefffffefffff7fffff7ffffbfffff3f",
		"ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff3f",
		"fffffffffeffff7ffffffffffeffff7ffffffffffeffff7ffffffffffeffff7f",
		"ebffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	} {
		t.Run(s, func(t *testing.T) {
			assert.False(t, crypto.IsWeakPublicKey(publicKeyFromHex(t, s)))
		})
	}
	t.Run("generated", func(t *testing.T) {
		_, pk, err := crypto.GenerateKeyPair([]byte("strong key"))
		require.NoError(t, err)
		assert.False(t, crypto.IsWeakPublicKey(pk))
	})
}

// TestVerifyAcceptsForgedSignatureOfWeakKey fixes the behaviour of Verify, which must not check for weak keys.
// The Ride function sigVerify depends on it: the Scala node doesn't check for weak keys there, so adding
// the check to Verify would make the results of scripts differ. Callers that need the check have to
// use IsWeakPublicKey explicitly.
func TestVerifyAcceptsForgedSignatureOfWeakKey(t *testing.T) {
	data := []byte("message that nobody signed")
	for _, s := range weakPublicKeysHex() {
		t.Run(s, func(t *testing.T) {
			pk := publicKeyFromHex(t, s)
			sig := cryptotest.ForgeWeakKeySignature(t, pk, data)
			assert.True(t, crypto.Verify(pk, sig, data))
		})
	}
}
