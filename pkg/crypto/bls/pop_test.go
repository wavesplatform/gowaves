package bls_test

import (
	"fmt"
	"math"
	"testing"

	"github.com/mr-tron/base58/base58"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/bls"
)

func TestPoPRoundTrip(t *testing.T) {
	for i, test := range []struct {
		height uint32
	}{
		{height: 0},
		{height: 1},
		{height: 123456},
		{height: 4294967295},
		{height: math.MaxInt32},
	} {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			sk, err := secretKeyFromWavesSecretKey(randWavesSK(t))
			require.NoError(t, err)
			pk, err := sk.PublicKey()
			require.NoError(t, err)
			msg, sig, err := bls.ProvePoP(sk, pk, test.height, nil)
			assert.NoError(t, err)
			assert.Len(t, msg, bls.PoPMessageSize)
			ok, err := bls.VerifyPoP(pk, test.height, nil, sig)
			assert.NoError(t, err)
			assert.True(t, ok)
			ok, err = bls.VerifyPoP(pk, 13, nil, sig)
			assert.NoError(t, err)
			assert.False(t, ok)
		})
	}
}

func TestPoPVerifyScalaCompatibility(t *testing.T) {
	for i, test := range []struct {
		pk     string
		msg    string
		height uint32
		sig    string
	}{
		{
			pk:     "7QtCEETGT76GHP7gR3Qc9DQzNjJYbxn4UJ7Bz7RofMQx5RJY7mZNveuFNfgJYg2kLn",
			msg:    "ixUCXhhDbpRXVM3Cnaog2MNLRVt3R9oRgnNnrtCtxv35Lac2KQYMQkKNmHW9wt35dDA6vfU",
			height: 3,
			sig: "my5jyvoghjn94fQU1HQ5EN4WLdxhVzMZJJVY2F8nQ9kDJDr1wCoPrnLvY3xF6FiDJ2wWK8C" +
				"EeWd2NTKhFMB4chDSwRLRw2xPT45kMC726watbDx8cuF3omkwsZpRDKyX4x4",
		},
		{
			pk:     "7QtCEETGT76GHP7gR3Qc9DQzNjJYbxn4UJ7Bz7RofMQx5RJY7mZNveuFNfgJYg2kLn",
			msg:    "ixUCXhhDbpRXVM3Cnaog2MNLRVt3R9oRgnNnrtCtxv35Lac2KQYMQkKNmHW9wt35dDA6vfX",
			height: 6,
			sig: "ud4JBLaM8oqK5BmRAo1eXrTQPqD6fJ6yP1f6YovRV2P2ykKxgcgsv12wMvDNzLhd7KD96Nq" +
				"bUU88Ffqzsn47c1vBGrH6jR1NCbs9snf2FPiBTsX46eL95rgysCmZLiXsN29",
		},
	} {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			pk, err := bls.NewPublicKeyFromBase58(test.pk)
			require.NoError(t, err)
			sig, err := bls.NewSignatureFromBase58(test.sig)
			require.NoError(t, err)
			msg, err := base58.Decode(test.msg)
			require.NoError(t, err)
			// The message built from the key and the height is the one signed by Scala.
			assert.Equal(t, msg, bls.BuildPoPMessage(pk, test.height, nil))
			ok, err := bls.VerifyPoP(pk, test.height, nil, sig)
			assert.NoError(t, err)
			assert.True(t, ok)
		})
	}
}

func TestBuildPoPMessage(t *testing.T) {
	sk, err := secretKeyFromWavesSecretKey(randWavesSK(t))
	require.NoError(t, err)
	pk, err := sk.PublicKey()
	require.NoError(t, err)
	_, sender, err := crypto.GenerateKeyPair([]byte("sender"))
	require.NoError(t, err)
	const height uint32 = 0x01020304

	unbound := bls.BuildPoPMessage(pk, height, nil)
	require.Len(t, unbound, bls.PoPMessageSize)
	assert.Equal(t, pk.Bytes(), unbound[:bls.PublicKeySize])
	assert.Equal(t, []byte{1, 2, 3, 4}, unbound[bls.PublicKeySize:])

	bound := bls.BuildPoPMessage(pk, height, &sender)
	require.Len(t, bound, bls.SenderBoundPoPMessageSize)
	assert.Equal(t, unbound, bound[:bls.PoPMessageSize])
	assert.Equal(t, sender.Bytes(), bound[bls.PoPMessageSize:])
}

func TestPoPSenderBound(t *testing.T) {
	sk, err := secretKeyFromWavesSecretKey(randWavesSK(t))
	require.NoError(t, err)
	pk, err := sk.PublicKey()
	require.NoError(t, err)
	_, sender, err := crypto.GenerateKeyPair([]byte("sender"))
	require.NoError(t, err)
	_, other, err := crypto.GenerateKeyPair([]byte("other"))
	require.NoError(t, err)
	const height uint32 = 3001

	msg, boundSig, err := bls.ProvePoP(sk, pk, height, &sender)
	require.NoError(t, err)
	assert.Equal(t, bls.BuildPoPMessage(pk, height, &sender), msg)
	_, unboundSig, err := bls.ProvePoP(sk, pk, height, nil)
	require.NoError(t, err)

	for i, test := range []struct {
		sender *crypto.PublicKey
		sig    bls.Signature
		ok     bool
	}{
		{sender: &sender, sig: boundSig, ok: true},
		{sender: nil, sig: unboundSig, ok: true},
		{sender: nil, sig: boundSig, ok: false},       // Bound proof does not verify as unbound.
		{sender: &sender, sig: unboundSig, ok: false}, // Unbound proof does not verify as bound.
		{sender: &other, sig: boundSig, ok: false},    // Bound proof does not verify for another sender.
		{sender: &other, sig: unboundSig, ok: false},  // Unbound proof does not verify for any sender.
	} {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			ok, vErr := bls.VerifyPoP(pk, height, test.sender, test.sig)
			require.NoError(t, vErr)
			assert.Equal(t, test.ok, ok)
		})
	}
}
