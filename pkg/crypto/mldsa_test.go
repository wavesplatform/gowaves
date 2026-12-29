package crypto_test

import (
	"crypto/mldsa"
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
)

type mlDSATestLevel struct {
	number int
	level  crypto.MLDSALevel
	params mldsa.Parameters
	pkSize int
	sgSize int
}

func mlDSATestLevels() []mlDSATestLevel {
	return []mlDSATestLevel{
		{number: 44, level: crypto.MLDSA44, params: mldsa.MLDSA44(), pkSize: 1312, sgSize: 2420},
		{number: 65, level: crypto.MLDSA65, params: mldsa.MLDSA65(), pkSize: 1952, sgSize: 3309},
		{number: 87, level: crypto.MLDSA87, params: mldsa.MLDSA87(), pkSize: 2592, sgSize: 4627},
	}
}

func TestMLDSALevelSizes(t *testing.T) {
	for _, tl := range mlDSATestLevels() {
		t.Run(tl.level.String(), func(t *testing.T) {
			assert.Equal(t, "ML-DSA-"+strconv.Itoa(tl.number), tl.level.String())
			assert.Equal(t, tl.pkSize, tl.level.PublicKeySize())
			assert.Equal(t, tl.sgSize, tl.level.SignatureSize())
			assert.Equal(t, tl.pkSize, tl.params.PublicKeySize())
			assert.Equal(t, tl.sgSize, tl.params.SignatureSize())
		})
	}
	unknown := crypto.MLDSALevel(0)
	assert.Equal(t, "ML-DSA(0)", unknown.String())
	assert.Zero(t, unknown.PublicKeySize())
	assert.Zero(t, unknown.SignatureSize())
}

func TestMLDSAVerify(t *testing.T) {
	for _, tl := range mlDSATestLevels() {
		t.Run(tl.level.String(), func(t *testing.T) {
			sk, err := mldsa.GenerateKey(tl.params)
			require.NoError(t, err)
			pk := sk.PublicKey().Bytes()
			require.Len(t, pk, tl.pkSize)
			msg := []byte("message to sign with ML-DSA")
			sig, err := sk.Sign(nil, msg, nil)
			require.NoError(t, err)
			require.Len(t, sig, tl.sgSize)

			assert.True(t, crypto.MLDSAVerify(tl.level, msg, sig, pk), "valid signature")

			altered := append([]byte(nil), msg...)
			altered[0] ^= 0x01
			assert.False(t, crypto.MLDSAVerify(tl.level, altered, sig, pk), "altered message")

			badSig := append([]byte(nil), sig...)
			badSig[len(badSig)/2] ^= 0x01
			assert.False(t, crypto.MLDSAVerify(tl.level, msg, badSig, pk), "altered signature")

			assert.False(t, crypto.MLDSAVerify(tl.level, msg, sig[:len(sig)-1], pk), "short signature")
			assert.False(t, crypto.MLDSAVerify(tl.level, msg, append(sig, 0), pk), "long signature")
			assert.False(t, crypto.MLDSAVerify(tl.level, msg, sig, pk[:len(pk)-1]), "short public key")
			assert.False(t, crypto.MLDSAVerify(tl.level, msg, sig, append(pk, 0)), "long public key")
			assert.False(t, crypto.MLDSAVerify(tl.level, msg, nil, nil), "empty signature and key")

			other, err := mldsa.GenerateKey(tl.params)
			require.NoError(t, err)
			assert.False(t, crypto.MLDSAVerify(tl.level, msg, sig, other.PublicKey().Bytes()), "other key")

			ctxSig, err := sk.Sign(nil, msg, &mldsa.Options{Context: "ctx"})
			require.NoError(t, err)
			assert.False(t, crypto.MLDSAVerify(tl.level, msg, ctxSig, pk), "signature with context")
		})
	}
}

func TestMLDSAVerifyCrossLevel(t *testing.T) {
	levels := mlDSATestLevels()
	for _, signer := range levels {
		sk, err := mldsa.GenerateKey(signer.params)
		require.NoError(t, err)
		msg := []byte("cross level")
		sig, err := sk.Sign(nil, msg, nil)
		require.NoError(t, err)
		for _, verifier := range levels {
			if verifier.level == signer.level {
				continue
			}
			assert.False(t, crypto.MLDSAVerify(verifier.level, msg, sig, sk.PublicKey().Bytes()),
				"signed with %s, verified with %s", signer.level, verifier.level)
		}
	}
}

func TestMLDSAVerifyUnknownLevel(t *testing.T) {
	sk, err := mldsa.GenerateKey(mldsa.MLDSA44())
	require.NoError(t, err)
	msg := []byte("unknown level")
	sig, err := sk.Sign(nil, msg, nil)
	require.NoError(t, err)
	assert.False(t, crypto.MLDSAVerify(crypto.MLDSALevel(0), msg, sig, sk.PublicKey().Bytes()))
}

// TestMLDSABouncyCastleVectors checks the vectors in testdata/mldsa_bouncycastle.json.
// The vectors were produced with BouncyCastle (bcprov-jdk18on 1.87), the library the Scala node uses, by
// the Java generator program given in the Technical Details of the plan
// docs/plans/20261215-02-ride-v10-mldsa-verification.md (moved to docs/plans/completed when done).
// For each level the 32-byte seed gives the private key, the message is signed once in pure mode with
// an empty context (signature) and once with the context "ctx" (signatureWithContext).
func TestMLDSABouncyCastleVectors(t *testing.T) {
	type vector struct {
		Level                int    `json:"level"`
		Seed                 []byte `json:"seed"`
		PublicKey            []byte `json:"publicKey"`
		Message              []byte `json:"message"`
		Signature            []byte `json:"signature"`
		SignatureWithContext []byte `json:"signatureWithContext"`
	}
	data, err := os.ReadFile("testdata/mldsa_bouncycastle.json")
	require.NoError(t, err)
	var vectors []vector
	require.NoError(t, json.Unmarshal(data, &vectors))
	require.Len(t, vectors, 3)

	levels := make(map[int]mlDSATestLevel)
	for _, tl := range mlDSATestLevels() {
		levels[tl.number] = tl
	}
	for _, v := range vectors {
		t.Run(strconv.Itoa(v.Level), func(t *testing.T) {
			tl, ok := levels[v.Level]
			require.True(t, ok, "unexpected level %d", v.Level)

			sk, skErr := mldsa.NewPrivateKey(tl.params, v.Seed)
			require.NoError(t, skErr)
			assert.Equal(t, v.PublicKey, sk.PublicKey().Bytes(), "public key from seed")

			assert.True(t, crypto.MLDSAVerify(tl.level, v.Message, v.Signature, v.PublicKey), "signature")
			assert.False(t, crypto.MLDSAVerify(tl.level, v.Message, v.SignatureWithContext, v.PublicKey),
				"signature with context")
		})
	}
}

func BenchmarkMLDSAVerify(b *testing.B) {
	for _, tl := range mlDSATestLevels() {
		b.Run(tl.level.String(), func(b *testing.B) {
			sk, err := mldsa.GenerateKey(tl.params)
			require.NoError(b, err)
			pk := sk.PublicKey().Bytes()
			msg := []byte("benchmark message")
			sig, err := sk.Sign(nil, msg, nil)
			require.NoError(b, err)
			b.ReportAllocs()
			for b.Loop() {
				if !crypto.MLDSAVerify(tl.level, msg, sig, pk) {
					b.Fatal("verification failed")
				}
			}
		})
	}
}
