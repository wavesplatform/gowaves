package proto_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/bls"
	"github.com/wavesplatform/gowaves/pkg/proto"
)

// TestChallengedHeaderKeepsSignedFields checks that the original block of a challenge is restored exactly as it was
// signed. The Scala node writes the finalization voting of the original block to the challenged header, and challenges
// blocks without a state hash too.
func TestChallengedHeaderKeepsSignedFields(t *testing.T) {
	const scheme = weakKeysTestScheme
	challengerSK, challengerPK, err := crypto.GenerateKeyPair([]byte("challenger"))
	require.NoError(t, err)
	challengedSK, challengedPK, err := crypto.GenerateKeyPair([]byte("challenged"))
	require.NoError(t, err)
	blsSK, err := bls.GenerateSecretKey([]byte("seed of the BLS key of the endorser"))
	require.NoError(t, err)
	sig, err := bls.Sign(blsSK, []byte("endorsement"))
	require.NoError(t, err)

	voting := &proto.FinalizationVoting{
		EndorserIndexes:                []uint32{1, 3},
		FinalizedBlockHeight:           5,
		AggregatedEndorsementSignature: &sig,
		ConflictEndorsements: []proto.BlockEndorsement{{
			EndorserIndex:        2,
			FinalizedBlockID:     proto.NewBlockIDFromDigest(crypto.Digest{4}),
			FinalizedBlockHeight: 4,
			EndorsedBlockID:      proto.NewBlockIDFromDigest(crypto.Digest{1}),
			Signature:            sig,
		}},
	}
	for _, tc := range []struct {
		name      string
		voting    *proto.FinalizationVoting
		stateHash *crypto.Digest
	}{
		{"no voting", nil, &crypto.Digest{3}},
		{"voting", voting, &crypto.Digest{3}},
		{"no state hash", nil, nil},
		{"zero state hash", nil, &crypto.Digest{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := newWeakKeysTestBlock(t, proto.ProtobufBlockVersion, challengedPK)
			original.StateHash = tc.stateHash
			original.FinalizationVoting = tc.voting
			require.NoError(t, original.Sign(scheme, challengedSK))
			require.NoError(t, original.GenerateBlockID(scheme))

			b := newWeakKeysTestBlock(t, proto.ProtobufBlockVersion, challengerPK)
			b.StateHash = &crypto.Digest{2}
			b.ChallengedHeader = &proto.ChallengedHeader{
				Timestamp:          original.Timestamp,
				NxtConsensus:       original.NxtConsensus,
				Features:           original.Features,
				GeneratorPublicKey: original.GeneratorPublicKey,
				RewardVote:         original.RewardVote,
				StateHash:          original.StateHash,
				BlockSignature:     original.BlockSignature,
				FinalizationVoting: original.FinalizationVoting,
			}
			require.NoError(t, b.Sign(scheme, challengerSK))
			require.NoError(t, b.GenerateBlockID(scheme))

			data, mErr := b.Marshal(scheme)
			require.NoError(t, mErr)
			restored := new(proto.Block)
			require.NoError(t, restored.UnmarshalFromProtobuf(data))
			require.NoError(t, restored.GenerateBlockID(scheme))
			assert.Equal(t, b.BlockID(), restored.BlockID())
			assert.Equal(t, tc.voting, restored.ChallengedHeader.FinalizationVoting)
			assert.Equal(t, tc.stateHash, restored.ChallengedHeader.StateHash)
			assert.Nil(t, restored.FinalizationVoting)

			ok, vErr := restored.VerifySignature(scheme)
			require.NoError(t, vErr)
			assert.True(t, ok)
			header, challenged := restored.OriginalHeader()
			require.True(t, challenged)
			require.NoError(t, header.GenerateBlockID(scheme))
			assert.Equal(t, original.BlockID(), header.BlockID())
		})
	}
	t.Run("invalid voting", func(t *testing.T) {
		b := newWeakKeysTestBlock(t, proto.ProtobufBlockVersion, challengerPK)
		b.ChallengedHeader = &proto.ChallengedHeader{
			NxtConsensus:       b.NxtConsensus,
			FinalizationVoting: &proto.FinalizationVoting{EndorserIndexes: []uint32{1}, FinalizedBlockHeight: 1},
		}
		pb, pbErr := b.ToProtobuf(scheme)
		require.NoError(t, pbErr)
		pb.Header.ChallengedHeader.FinalizationVoting.AggregatedEndorsementSignature = []byte{1, 2, 3}
		data, mErr := proto.MarshalToProtobufDeterministic(pb)
		require.NoError(t, mErr)
		require.ErrorContains(t, new(proto.Block).UnmarshalFromProtobuf(data), "voting of challenged header")
	})
}
