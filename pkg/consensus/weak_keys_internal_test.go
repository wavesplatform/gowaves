package consensus

import (
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

const weakKeyError = "weak public key"

func weakKeys(t *testing.T) []crypto.PublicKey {
	var r []crypto.PublicKey
	for _, s := range []string{
		"0000000000000000000000000000000000000000000000000000000000000000",
		"e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b880",
		"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	} {
		b, err := hex.DecodeString(s)
		require.NoError(t, err)
		pk, err := crypto.NewPublicKeyFromBytes(b)
		require.NoError(t, err)
		require.True(t, crypto.IsWeakPublicKey(pk))
		r = append(r, pk)
	}
	return r
}

// TestVRFProviderWeakKeys checks the error and not only the result, because crypto.VerifyVRF returns false for
// all weak keys anyway.
func TestVRFProviderWeakKeys(t *testing.T) {
	gsp := VRFGenerationSignatureProvider
	msg := []byte("hit source")
	sk, pk, err := crypto.GenerateKeyPair([]byte("strong"))
	require.NoError(t, err)
	proof, err := gsp.GenerationSignature(sk, msg)
	require.NoError(t, err)

	for _, weak := range weakKeys(t) {
		ok, hs, vErr := gsp.VerifyGenerationSignature(weak, msg, proof, false)
		assert.NoError(t, vErr)
		assert.False(t, ok)
		assert.Empty(t, hs)
		ok, hs, vErr = gsp.VerifyGenerationSignature(weak, msg, proof, true)
		assert.ErrorContains(t, vErr, weakKeyError)
		assert.False(t, ok)
		assert.Empty(t, hs)
	}

	expected, err := gsp.HitSource(sk, msg)
	require.NoError(t, err)
	for _, denyWeakKey := range []bool{false, true} {
		ok, hs, vErr := gsp.VerifyGenerationSignature(pk, msg, proof, denyWeakKey)
		require.NoError(t, vErr)
		assert.True(t, ok)
		assert.Equal(t, expected, hs)
	}
}

// TestNXTProviderWeakKeys checks that weak keys are accepted, because there is no signature to forge.
func TestNXTProviderWeakKeys(t *testing.T) {
	gsp := NXTGenerationSignatureProvider
	msg := make([]byte, crypto.DigestSize)
	for _, weak := range weakKeys(t) {
		gs, err := gsp.GenerationSignature(weak, msg)
		require.NoError(t, err)
		for _, denyWeakKey := range []bool{false, true} {
			ok, hs, vErr := gsp.VerifyGenerationSignature(weak, msg, gs, denyWeakKey)
			require.NoError(t, vErr)
			assert.True(t, ok)
			assert.Equal(t, gs, hs)
		}
	}
}

// TestValidator_GenerateHitSource_WeakKeys checks that the activation of Ride V6 is taken at the height of the parent.
func TestValidator_GenerateHitSource_WeakKeys(t *testing.T) {
	const parentHeight = proto.Height(41)
	refHitSource := []byte("hit source")
	sk, pk, err := crypto.GenerateKeyPair([]byte("strong"))
	require.NoError(t, err)
	proof, err := VRFGenerationSignatureProvider.GenerationSignature(sk, refHitSource)
	require.NoError(t, err)
	expected, err := VRFGenerationSignatureProvider.HitSource(sk, refHitSource)
	require.NoError(t, err)

	for _, tc := range []struct {
		name             string
		activationHeight proto.Height
		weakErr          string
	}{
		{"inactive at the height of the block", parentHeight + 2, "invalid hit source"},
		{"active only at the height of the block", parentHeight + 1, "invalid hit source"},
		{"active at the height of the parent", parentHeight, weakKeyError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewMockstateInfoProvider(t)
			m.EXPECT().NewestIsActiveAtHeight(mock.Anything, mock.Anything).RunAndReturn(
				func(featureID int16, height uint64) (bool, error) {
					return featureID != int16(settings.RideV6) || height >= tc.activationHeight, nil
				})
			m.EXPECT().NewestHitSourceAtHeight(parentHeight).Return(refHitSource, nil)
			v := NewValidator(m, settings.MustDefaultCustomSettings(), timeMock{})

			header := validProtoHeader()
			header.GenSignature = proof
			for _, weak := range weakKeys(t) {
				header.GeneratorPublicKey = weak
				_, hsErr := v.GenerateHitSource(parentHeight, header)
				assert.ErrorContains(t, hsErr, tc.weakErr)
			}
			header.GeneratorPublicKey = pk
			hs, hsErr := v.GenerateHitSource(parentHeight, header)
			require.NoError(t, hsErr)
			assert.Equal(t, expected, hs)
		})
	}
}
