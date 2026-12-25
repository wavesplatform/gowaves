package fsm

import (
	"bytes"
	"errors"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/cryptotest"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/state"
)

const weakKeysTestScheme = proto.TestNetScheme

type signFunc func(t *testing.T, body []byte) crypto.Signature

// newExtendedBlock makes a signed block of the generator and a signed microblock that extends it.
func newExtendedBlock(t *testing.T, pk crypto.PublicKey, sign signFunc) (*proto.Block, *proto.MicroBlock) {
	const timestamp, baseTarget = 1, 100
	newBlock := func(stateHash crypto.Digest) *proto.Block {
		b, err := proto.CreateBlock(nil, timestamp, testBlockID(t, "parent"), pk,
			proto.NxtConsensus{BaseTarget: baseTarget, GenSignature: make([]byte, crypto.ProofSize)},
			proto.ProtobufBlockVersion, nil, -1, weakKeysTestScheme, &stateHash, nil)
		require.NoError(t, err)
		body, err := b.MarshalHeaderToProtobufWithoutSignature(weakKeysTestScheme)
		require.NoError(t, err)
		b.BlockSignature = sign(t, body)
		require.True(t, crypto.Verify(pk, b.BlockSignature, body))
		return b
	}
	extendedStateHash := crypto.Digest{2}
	top, extended := newBlock(crypto.Digest{1}), newBlock(extendedStateHash)
	micro := &proto.MicroBlock{
		VersionField:          top.Version,
		Reference:             top.BlockID(),
		TotalResBlockSigField: extended.BlockSignature,
		TotalBlockID:          extended.BlockID(),
		SenderPK:              pk,
		StateHash:             &extendedStateHash,
	}
	body := new(bytes.Buffer)
	_, err := micro.WriteWithoutSignature(weakKeysTestScheme, body)
	require.NoError(t, err)
	micro.Signature = sign(t, body.Bytes())
	return top, micro
}

// TestCheckAndAppendMicroBlockWeakKey checks that a microblock of a generator with a weak key is rejected because of
// the signature of the extended block. The signature of the microblock itself is accepted, as in the Scala node.
func TestCheckAndAppendMicroBlockWeakKey(t *testing.T) {
	// The error of the first call of the state after all signatures are checked.
	errSignaturesAccepted := errors.New("signatures are accepted")
	const extendedBlockErr = "incorrect signature for applied microblock"

	sk, strong, err := crypto.GenerateKeyPair([]byte("strong generator"))
	require.NoError(t, err)
	signStrong := func(t *testing.T, body []byte) crypto.Signature {
		sig, sErr := crypto.Sign(sk, body)
		require.NoError(t, sErr)
		return sig
	}
	weak := crypto.PublicKey{}
	signWeak := func(t *testing.T, body []byte) crypto.Signature {
		return cryptotest.ForgeWeakKeySignature(t, weak, body)
	}
	for _, tc := range []struct {
		name   string
		append func(info BaseInfo, st *state.MockState, micro *proto.MicroBlock) error
	}{
		{"NG", func(info BaseInfo, st *state.MockState, micro *proto.MicroBlock) error {
			st.EXPECT().Map(mock.Anything).Return(errSignaturesAccepted).Maybe()
			_, aErr := (&NGState{baseInfo: info}).checkAndAppendMicroBlock(micro)
			return aErr
		}},
		{"WaitMicroSnapshot", func(info BaseInfo, st *state.MockState, micro *proto.MicroBlock) error {
			st.EXPECT().BlockIDToHeight(mock.Anything).Return(0, errSignaturesAccepted).Maybe()
			_, aErr := (&WaitMicroSnapshotState{baseInfo: info}).checkAndAppendMicroBlock(micro, &proto.BlockSnapshot{})
			return aErr
		}},
	} {
		run := func(t *testing.T, pk crypto.PublicKey, sign signFunc) error {
			top, micro := newExtendedBlock(t, pk, sign)
			st := state.NewMockState(t)
			st.EXPECT().TopBlock().Return(top)
			return tc.append(BaseInfo{storage: st, scheme: weakKeysTestScheme}, st, micro)
		}
		t.Run(tc.name+"/strong", func(t *testing.T) {
			require.ErrorIs(t, run(t, strong, signStrong), errSignaturesAccepted)
		})
		t.Run(tc.name+"/weak", func(t *testing.T) {
			require.EqualError(t, run(t, weak, signWeak), extendedBlockErr)
		})
	}
}
