package proto_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto/bls"
	"github.com/wavesplatform/gowaves/pkg/proto"
)

func TestFinalizationVotingCombination(t *testing.T) {
	fv1 := &proto.FinalizationVoting{
		EndorserIndexes:                []uint32{0, 1, 2},
		FinalizedBlockHeight:           123,
		AggregatedEndorsementSignature: nil,
		ConflictEndorsements:           nil,
	}
	fv2 := &proto.FinalizationVoting{
		EndorserIndexes:                []uint32{3, 4, 5},
		FinalizedBlockHeight:           123,
		AggregatedEndorsementSignature: nil,
		ConflictEndorsements:           nil,
	}
	eb1 := proto.BlockEndorsement{
		EndorserIndex:        0,
		FinalizedBlockID:     proto.MustBlockIDFromBase58("4L1nScCRDdRkvVHwrhubtQtn5n7EWh68WFn6oZMt8KHW"),
		FinalizedBlockHeight: 123,
		EndorsedBlockID:      proto.MustBlockIDFromBase58("7rm2AyHHb2iud2hqid2jVD8z4cJ8iAuWQoAQ441VvfVc"),
		Signature:            bls.Signature{},
	}
	eb2 := proto.BlockEndorsement{
		EndorserIndex:        1,
		FinalizedBlockID:     proto.MustBlockIDFromBase58("4L1nScCRDdRkvVHwrhubtQtn5n7EWh68WFn6oZMt8KHW"),
		FinalizedBlockHeight: 123,
		EndorsedBlockID:      proto.MustBlockIDFromBase58("7rm2AyHHb2iud2hqid2jVD8z4cJ8iAuWQoAQ441VvfVc"),
		Signature:            bls.Signature{},
	}
	fv1c := &proto.FinalizationVoting{
		EndorserIndexes:                []uint32{0, 1, 2},
		FinalizedBlockHeight:           123,
		AggregatedEndorsementSignature: nil,
		ConflictEndorsements:           []proto.BlockEndorsement{eb1},
	}
	fv2c := &proto.FinalizationVoting{
		EndorserIndexes:                []uint32{3, 4, 5},
		FinalizedBlockHeight:           123,
		AggregatedEndorsementSignature: nil,
		ConflictEndorsements:           []proto.BlockEndorsement{eb2},
	}
	for i, test := range []struct {
		fv1 *proto.FinalizationVoting
		fv2 *proto.FinalizationVoting
		res *proto.FinalizationVoting
	}{
		{fv1, fv2, fv2},
		{nil, fv2, fv2},
		{fv1, nil, fv1},
		{nil, nil, nil},
		{nil, fv2c, fv2c},
		{fv1c, nil, fv1c},
		{fv1c, fv2c,
			&proto.FinalizationVoting{
				EndorserIndexes:                []uint32{3, 4, 5},
				FinalizedBlockHeight:           123,
				AggregatedEndorsementSignature: nil,
				ConflictEndorsements:           []proto.BlockEndorsement{eb1, eb2},
			},
		},
		{fv2c, fv1c,
			&proto.FinalizationVoting{
				EndorserIndexes:                []uint32{0, 1, 2},
				FinalizedBlockHeight:           123,
				AggregatedEndorsementSignature: nil,
				ConflictEndorsements:           []proto.BlockEndorsement{eb2, eb1},
			},
		},
		{fv1, fv2c, fv2c},
		{fv1c, fv2,
			&proto.FinalizationVoting{
				EndorserIndexes:                []uint32{3, 4, 5},
				FinalizedBlockHeight:           123,
				AggregatedEndorsementSignature: nil,
				ConflictEndorsements:           []proto.BlockEndorsement{eb1},
			},
		},
	} {
		t.Run(fmt.Sprintf("%d", i), func(t *testing.T) {
			r := proto.CombineFinalizationVoting(test.fv1, test.fv2)
			assert.Equal(t, test.res, r)
		})
	}
}

func TestFinalizationVotingCombinationWithConflictOnlyVoting(t *testing.T) {
	// A key-block voting with endorsements followed by a conflict-only voting carrying the round's finalized
	// height (the only good endorser turned into a conflict).
	sig := bls.Signature{1}
	eb := proto.BlockEndorsement{
		EndorserIndex:        0,
		FinalizedBlockID:     proto.MustBlockIDFromBase58("4L1nScCRDdRkvVHwrhubtQtn5n7EWh68WFn6oZMt8KHW"),
		FinalizedBlockHeight: 5,
		EndorsedBlockID:      proto.MustBlockIDFromBase58("7rm2AyHHb2iud2hqid2jVD8z4cJ8iAuWQoAQ441VvfVc"),
	}
	full := &proto.FinalizationVoting{
		EndorserIndexes:                []uint32{0},
		FinalizedBlockHeight:           123,
		AggregatedEndorsementSignature: &sig,
	}
	conflictOnly := &proto.FinalizationVoting{
		FinalizedBlockHeight: 5,
		ConflictEndorsements: []proto.BlockEndorsement{eb},
	}
	require.NoError(t, full.Validate())
	require.NoError(t, conflictOnly.Validate())

	r := proto.CombineFinalizationVoting(full, conflictOnly)
	require.NotNil(t, r)
	assert.Equal(t, conflictOnly, r)
	assert.NoError(t, r.Validate())
}

func TestFinalizationVotingValidation(t *testing.T) {
	buildConflicts := func(indexes []uint32) []proto.BlockEndorsement {
		if len(indexes) == 0 {
			return nil
		}
		res := make([]proto.BlockEndorsement, len(indexes))
		for i, idx := range indexes {
			be := proto.BlockEndorsement{
				EndorserIndex:        idx,
				FinalizedBlockID:     proto.MustBlockIDFromBase58("4L1nScCRDdRkvVHwrhubtQtn5n7EWh68WFn6oZMt8KHW"),
				FinalizedBlockHeight: 123,
				EndorsedBlockID:      proto.MustBlockIDFromBase58("7rm2AyHHb2iud2hqid2jVD8z4cJ8iAuWQoAQ441VvfVc"),
				Signature:            bls.Signature{},
			}
			res[i] = be
		}
		return res
	}
	for i, test := range []struct {
		indexes   []uint32
		conflicts []uint32
		fail      bool
		err       string
	}{
		{indexes: nil, conflicts: []uint32{2, 0, 1}, fail: false},
		{indexes: nil, conflicts: []uint32{2, 1, 2}, fail: true,
			err: "invalid finalization voting: duplicate conflicting endorsement with endorser index 2"},
		{indexes: []uint32{1, 2, 1}, conflicts: nil, fail: true,
			err: "invalid finalization voting: duplicate endorser index 1"},
		{indexes: []uint32{0, 2, 1}, conflicts: []uint32{2}, fail: true,
			err: "invalid finalization voting: duplicate endorser index 2"},
		{indexes: []uint32{0, 1, 2}, conflicts: []uint32{3, 4, 5}, fail: false},
		{indexes: []uint32{0, 1, 2}, conflicts: []uint32{4, 3, 2}, fail: true,
			err: "invalid finalization voting: duplicate endorser index 2",
		},
		{indexes: []uint32{0, 1, 2}, conflicts: []uint32{0, 3, 4}, fail: true,
			err: "invalid finalization voting: duplicate endorser index 0",
		},
		{indexes: []uint32{0, 1, 2}, conflicts: []uint32{1, 3, 4}, fail: true,
			err: "invalid finalization voting: duplicate endorser index 1",
		},
	} {
		t.Run(fmt.Sprintf("%d", i), func(t *testing.T) {
			// Aggregated signature is set only along with endorsements, otherwise Validate rejects the voting
			// before reaching the duplication checks.
			var sig *bls.Signature
			if len(test.indexes) > 0 {
				sig = &bls.Signature{}
			}
			fv := proto.FinalizationVoting{
				EndorserIndexes:                test.indexes,
				FinalizedBlockHeight:           123,
				AggregatedEndorsementSignature: sig,
				ConflictEndorsements:           buildConflicts(test.conflicts),
			}
			err := fv.Validate()
			if test.fail {
				assert.EqualError(t, err, test.err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestFinalizationVotingConsistencyValidation checks that every non-empty voting carries a finalized block height
// not less than the genesis block height, and the aggregated endorsement signature is present iff there are
// endorsements.
func TestFinalizationVotingConsistencyValidation(t *testing.T) {
	conflict := proto.BlockEndorsement{
		EndorserIndex:        0,
		FinalizedBlockID:     proto.MustBlockIDFromBase58("4L1nScCRDdRkvVHwrhubtQtn5n7EWh68WFn6oZMt8KHW"),
		FinalizedBlockHeight: 123,
		EndorsedBlockID:      proto.MustBlockIDFromBase58("7rm2AyHHb2iud2hqid2jVD8z4cJ8iAuWQoAQ441VvfVc"),
		Signature:            bls.Signature{},
	}
	conflicts := []proto.BlockEndorsement{conflict}
	sig := &bls.Signature{}
	for i, test := range []struct {
		indexes   []uint32
		conflicts []proto.BlockEndorsement
		height    proto.Height
		sig       *bls.Signature
		err       string
	}{
		{}, // Completely empty voting is valid, there is nothing to check.
		{indexes: nil, conflicts: conflicts, height: 5, sig: nil},         // Conflicts only with height, no signature.
		{indexes: nil, conflicts: conflicts, height: 1, sig: nil},         // Conflicts only with genesis height.
		{indexes: []uint32{1}, conflicts: nil, height: 123, sig: sig},     // Endorsements with height and signature.
		{indexes: []uint32{1}, conflicts: conflicts, height: 1, sig: sig}, // Both kinds of endorsements.
		{indexes: nil, conflicts: conflicts, height: 0, sig: nil, // Conflicts only, no height.
			err: "invalid finalization voting: finalized block height 0 is less than genesis block height 1"},
		{indexes: nil, conflicts: conflicts, height: 5, sig: sig, // Conflicts only with aggregated signature.
			err: "invalid finalization voting: aggregated endorsement signature in voting without endorsements"},
		{indexes: nil, conflicts: nil, height: 123, sig: nil,
			err: "invalid finalization voting: both endorsers and conflict endorsements are empty"},
		{indexes: nil, conflicts: nil, height: 0, sig: sig,
			err: "invalid finalization voting: both endorsers and conflict endorsements are empty"},
		{indexes: []uint32{1}, conflicts: nil, height: 0, sig: sig,
			err: "invalid finalization voting: finalized block height 0 is less than genesis block height 1"},
		{indexes: []uint32{1}, conflicts: nil, height: 123, sig: nil,
			err: "invalid finalization voting: no aggregated endorsement signature"},
		{indexes: nil, conflicts: conflicts, height: 0, sig: sig,
			err: "invalid finalization voting: finalized block height 0 is less than genesis block height 1"},
	} {
		t.Run(fmt.Sprintf("%d", i), func(t *testing.T) {
			fv := proto.FinalizationVoting{
				EndorserIndexes:                test.indexes,
				FinalizedBlockHeight:           test.height,
				AggregatedEndorsementSignature: test.sig,
				ConflictEndorsements:           test.conflicts,
			}
			err := fv.Validate()
			if test.err != "" {
				assert.EqualError(t, err, test.err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestFinalizationVotingProtobufRoundTrip(t *testing.T) {
	conflict := proto.BlockEndorsement{
		EndorserIndex:        0,
		FinalizedBlockID:     proto.MustBlockIDFromBase58("4L1nScCRDdRkvVHwrhubtQtn5n7EWh68WFn6oZMt8KHW"),
		FinalizedBlockHeight: 123,
		EndorsedBlockID:      proto.MustBlockIDFromBase58("7rm2AyHHb2iud2hqid2jVD8z4cJ8iAuWQoAQ441VvfVc"),
		Signature:            bls.Signature{},
	}
	sig := bls.Signature{}
	for i, fv := range []proto.FinalizationVoting{
		{
			EndorserIndexes:                []uint32{0, 1, 2},
			FinalizedBlockHeight:           123,
			AggregatedEndorsementSignature: &sig,
			ConflictEndorsements:           nil,
		},
		{ // Conflicting endorsements only with the round's finalized height, no aggregated signature.
			EndorserIndexes:                nil,
			FinalizedBlockHeight:           5,
			AggregatedEndorsementSignature: nil,
			ConflictEndorsements:           []proto.BlockEndorsement{conflict},
		},
		{ // Both endorsements and conflicting endorsements.
			EndorserIndexes:                []uint32{3, 7},
			FinalizedBlockHeight:           123,
			AggregatedEndorsementSignature: &sig,
			ConflictEndorsements:           []proto.BlockEndorsement{conflict},
		},
	} {
		t.Run(fmt.Sprintf("%d", i), func(t *testing.T) {
			require.NoError(t, fv.Validate())
			b, err := fv.Marshal()
			require.NoError(t, err)
			var r proto.FinalizationVoting
			require.NoError(t, r.UnmarshalFromProtobuf(b))
			require.NoError(t, r.Validate())
			// Unmarshalling produces empty slices instead of nil ones, normalize the expected value before comparison.
			expected := fv
			if expected.EndorserIndexes == nil {
				expected.EndorserIndexes = []uint32{}
			}
			if expected.ConflictEndorsements == nil {
				expected.ConflictEndorsements = []proto.BlockEndorsement{}
			}
			assert.Equal(t, expected, r) // All fields must be preserved.
			rb, err := r.Marshal()
			require.NoError(t, err)
			assert.Equal(t, b, rb) // Serialization must be stable, block ID and signature depend on it.
		})
	}
}
