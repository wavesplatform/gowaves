package fsm //nolint:testpackage // White-box tests of the unexported NGState internals.

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/bls"
	"github.com/wavesplatform/gowaves/pkg/miner/endorsementpool"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/state"
)

type recordingActions struct {
	sentEndorsements []*proto.BlockEndorsement
}

func (a *recordingActions) SendScore(currentScorer) {}

func (a *recordingActions) SendBlock(*proto.Block) {}

func (a *recordingActions) SendEndorseBlock(e *proto.BlockEndorsement) {
	a.sentEndorsements = append(a.sentEndorsements, e)
}

func testBlockID(t *testing.T, s string) proto.BlockID {
	t.Helper()
	d, err := crypto.FastHash([]byte(s))
	require.NoError(t, err)
	return proto.NewBlockIDFromDigest(d)
}

func testBLSKeyPair(t *testing.T, seed string) (bls.SecretKey, bls.PublicKey) {
	t.Helper()
	sk, err := bls.GenerateSecretKey([]byte(seed))
	require.NoError(t, err)
	pk, err := sk.PublicKey()
	require.NoError(t, err)
	return sk, pk
}

func testSignedEndorsement(
	t *testing.T, finalizedID proto.BlockID, finalizedHeight uint32, endorsedID proto.BlockID,
	sk bls.SecretKey,
) *proto.BlockEndorsement {
	t.Helper()
	e := &proto.BlockEndorsement{
		EndorserIndex:        1,
		FinalizedBlockID:     finalizedID,
		FinalizedBlockHeight: finalizedHeight,
		EndorsedBlockID:      endorsedID,
	}
	msg, err := e.CryptoMessage().Bytes()
	require.NoError(t, err)
	e.Signature, err = bls.Sign(sk, msg)
	require.NoError(t, err)
	return e
}

func newTestNGState(t *testing.T, st state.State, actions Actions) (*NGState, *endorsementpool.EndorsementPool) {
	t.Helper()
	pool, err := endorsementpool.NewEndorsementPool(5)
	require.NoError(t, err)
	return &NGState{baseInfo: BaseInfo{storage: st, endorsements: pool, actions: actions}}, pool
}

func TestRouteBlockEndorsement_FinalizedHeight(t *testing.T) {
	const roundFinalizedHeight proto.Height = 10
	parentID := testBlockID(t, "parent")
	sk, pk := testBLSKeyPair(t, "endorser")
	gi := state.GeneratorInfo{Index: 1, BLSPublicKey: pk, Balance: 100}

	for _, tc := range []struct {
		name            string
		finalizedHeight proto.Height
		added           bool
		// A future finalized height is never a conflict, so the local header is not looked up for it.
		futureHeight bool
	}{
		{name: "round finalized height is accepted", finalizedHeight: roundFinalizedHeight, added: true},
		{name: "older canonical finalized height is ignored", finalizedHeight: roundFinalizedHeight - 3},
		{name: "future finalized height is ignored", finalizedHeight: roundFinalizedHeight + 1, futureHeight: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			finalizedID := testBlockID(t, "canonical")
			st := state.NewMockState(t)
			st.EXPECT().LastFinalizedHeight().Return(roundFinalizedHeight, nil)
			if !tc.futureHeight {
				// The endorsed finalized block is canonical, so the endorsement is not a conflict.
				st.EXPECT().HeaderByHeight(tc.finalizedHeight).
					Return(&proto.BlockHeader{Version: proto.ProtobufBlockVersion, ID: finalizedID}, nil)
			}
			actions := &recordingActions{}
			a, pool := newTestNGState(t, st, actions)

			e := testSignedEndorsement(t, finalizedID, uint32(tc.finalizedHeight), parentID, sk)
			require.NoError(t, a.routeBlockEndorsement(e, gi, parentID))

			if tc.added {
				assert.Equal(t, 1, pool.Len())
				assert.Len(t, actions.sentEndorsements, 1)
				return
			}
			assert.Equal(t, 0, pool.Len(), "endorsement with a non-round finalized height must not enter the pool")
			assert.Empty(t, actions.sentEndorsements, "ignored endorsement must not be forwarded")
			assert.False(t, pool.HasUpdate())
		})
	}
}

func TestTryGetCurrentFinalizationVoting_ConflictsOnlyUsesRoundFinalizedHeight(t *testing.T) {
	const (
		height               proto.Height = 100
		roundFinalizedHeight proto.Height = 42
	)
	st := state.NewMockState(t)
	st.EXPECT().CommittedGenerators(height).Return(nil, nil)
	st.EXPECT().LastFinalizedHeight().Return(roundFinalizedHeight, nil)
	a, pool := newTestNGState(t, st, &recordingActions{})

	sk, _ := testBLSKeyPair(t, "conflicting")
	require.True(t, pool.AddConflict(testSignedEndorsement(t, testBlockID(t, "fork"), 7,
		testBlockID(t, "parent"), sk)))

	fv, err := a.tryGetCurrentFinalizationVoting(height)
	require.NoError(t, err)
	require.NotNil(t, fv)
	assert.Equal(t, roundFinalizedHeight, fv.FinalizedBlockHeight)
	assert.Empty(t, fv.EndorserIndexes)
	assert.Nil(t, fv.AggregatedEndorsementSignature)
	assert.Len(t, fv.ConflictEndorsements, 1)
	assert.NoError(t, fv.Validate())
}

func TestTryGetCurrentFinalizationVoting_GoodEndorsementsUseEndorsedHeight(t *testing.T) {
	const (
		height               proto.Height = 100
		endorsedHeight       proto.Height = 42
		roundFinalizedHeight proto.Height = 50
	)
	st := state.NewMockState(t)
	st.EXPECT().CommittedGenerators(height).Return(nil, nil)
	st.EXPECT().LastFinalizedHeight().Return(roundFinalizedHeight, nil)
	a, pool := newTestNGState(t, st, &recordingActions{})

	sk, pk := testBLSKeyPair(t, "endorser")
	e := testSignedEndorsement(t, testBlockID(t, "canonical"), uint32(endorsedHeight),
		testBlockID(t, "parent"), sk)
	added, err := pool.Add(e, pk, 100)
	require.NoError(t, err)
	require.True(t, added)

	fv, err := a.tryGetCurrentFinalizationVoting(height)
	require.NoError(t, err)
	require.NotNil(t, fv)
	assert.Equal(t, endorsedHeight, fv.FinalizedBlockHeight,
		"with good endorsements the voting height must come from the endorsements")
	assert.Equal(t, []uint32{1}, fv.EndorserIndexes)
	assert.NotNil(t, fv.AggregatedEndorsementSignature)
	assert.Empty(t, fv.ConflictEndorsements)
	assert.NoError(t, fv.Validate())
}

func TestTryGetCurrentFinalizationVoting_LastFinalizedHeightError(t *testing.T) {
	const height proto.Height = 100
	errStorage := errors.New("storage failure")
	st := state.NewMockState(t)
	st.EXPECT().CommittedGenerators(height).Return(nil, nil)
	st.EXPECT().LastFinalizedHeight().Return(0, errStorage)
	a, pool := newTestNGState(t, st, &recordingActions{})

	sk, _ := testBLSKeyPair(t, "conflicting")
	require.True(t, pool.AddConflict(testSignedEndorsement(t, testBlockID(t, "fork"), 7,
		testBlockID(t, "parent"), sk)))

	fv, err := a.tryGetCurrentFinalizationVoting(height)
	assert.Nil(t, fv)
	assert.ErrorIs(t, err, errStorage)
}

// TestTryGetCurrentFinalizationVoting_SkipsParentHeightVoting checks that the miner never forms a voting whose
// finalized height is the parent block height (or above), since the block finalizer rejects such a voting.
func TestTryGetCurrentFinalizationVoting_SkipsParentHeightVoting(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		height               proto.Height
		roundFinalizedHeight proto.Height
		good                 bool
		skipped              bool
	}{
		{name: "conflicts only, grandparent height", height: 10, roundFinalizedHeight: 8},
		{name: "conflicts only, parent height", height: 10, roundFinalizedHeight: 9, skipped: true},
		{name: "conflicts only, genesis parent", height: 2, roundFinalizedHeight: 1, skipped: true},
		{name: "good endorsements, grandparent height", height: 10, roundFinalizedHeight: 8, good: true},
		{name: "good endorsements, parent height", height: 10, roundFinalizedHeight: 9, good: true, skipped: true},
		{name: "good endorsements, genesis parent", height: 2, roundFinalizedHeight: 1, good: true, skipped: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := state.NewMockState(t)
			st.EXPECT().CommittedGenerators(tc.height).Return(nil, nil)
			st.EXPECT().LastFinalizedHeight().Return(tc.roundFinalizedHeight, nil)
			a, pool := newTestNGState(t, st, &recordingActions{})

			sk, pk := testBLSKeyPair(t, "endorser")
			if tc.good {
				e := testSignedEndorsement(t, testBlockID(t, "canonical"), uint32(tc.roundFinalizedHeight),
					testBlockID(t, "parent"), sk)
				added, err := pool.Add(e, pk, 100)
				require.NoError(t, err)
				require.True(t, added)
			} else {
				require.True(t, pool.AddConflict(testSignedEndorsement(t, testBlockID(t, "fork"), 1,
					testBlockID(t, "parent"), sk)))
			}

			fv, err := a.tryGetCurrentFinalizationVoting(tc.height)
			if tc.skipped {
				assert.Nil(t, fv)
				assert.ErrorIs(t, err, errNoEndorsements)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, fv)
			assert.Equal(t, tc.roundFinalizedHeight, fv.FinalizedBlockHeight)
		})
	}
}

func TestRouteBlockEndorsement_Conflict(t *testing.T) {
	const (
		roundFinalizedHeight proto.Height = 10
		conflictHeight       proto.Height = roundFinalizedHeight - 3
	)
	parentID := testBlockID(t, "parent")
	sk, pk := testBLSKeyPair(t, "endorser")
	gi := state.GeneratorInfo{Index: 1, BLSPublicKey: pk, Balance: 100}

	st := state.NewMockState(t)
	st.EXPECT().LastFinalizedHeight().Return(roundFinalizedHeight, nil)
	// The local block at the endorsement's finalized height differs from the endorsed one.
	st.EXPECT().HeaderByHeight(conflictHeight).
		Return(&proto.BlockHeader{Version: proto.ProtobufBlockVersion, ID: testBlockID(t, "canonical")}, nil)
	actions := &recordingActions{}
	a, pool := newTestNGState(t, st, actions)

	e := testSignedEndorsement(t, testBlockID(t, "fork"), uint32(conflictHeight), parentID, sk)
	require.NoError(t, a.routeBlockEndorsement(e, gi, parentID))
	assert.Len(t, pool.ConflictEndorsements(), 1, "conflicting endorsement at an older height must be recorded")
	assert.Len(t, actions.sentEndorsements, 1, "conflicting endorsement must be forwarded")
	assert.Equal(t, 0, pool.Len(), "conflicting endorsement must not enter the good endorsements")

	// The same conflict delivered again is neither recorded nor forwarded twice.
	require.NoError(t, a.routeBlockEndorsement(e, gi, parentID))
	assert.Len(t, pool.ConflictEndorsements(), 1)
	assert.Len(t, actions.sentEndorsements, 1)
}

func TestRouteBlockEndorsement_ConflictWithInvalidSignature(t *testing.T) {
	const (
		roundFinalizedHeight proto.Height = 10
		conflictHeight       proto.Height = roundFinalizedHeight - 3
	)
	parentID := testBlockID(t, "parent")
	canonicalID := testBlockID(t, "canonical")
	sk, pk := testBLSKeyPair(t, "endorser")
	forgerSK, _ := testBLSKeyPair(t, "forger")
	gi := state.GeneratorInfo{Index: 1, BLSPublicKey: pk, Balance: 100}

	st := state.NewMockState(t)
	st.EXPECT().LastFinalizedHeight().Return(roundFinalizedHeight, nil)
	st.EXPECT().HeaderByHeight(roundFinalizedHeight).
		Return(&proto.BlockHeader{Version: proto.ProtobufBlockVersion, ID: canonicalID}, nil)
	st.EXPECT().HeaderByHeight(conflictHeight).
		Return(&proto.BlockHeader{Version: proto.ProtobufBlockVersion, ID: canonicalID}, nil)
	actions := &recordingActions{}
	a, pool := newTestNGState(t, st, actions)

	// The generator's honest endorsement enters the pool.
	good := testSignedEndorsement(t, canonicalID, uint32(roundFinalizedHeight), parentID, sk)
	require.NoError(t, a.routeBlockEndorsement(good, gi, parentID))
	require.Equal(t, 1, pool.Len())
	require.Len(t, actions.sentEndorsements, 1)

	// A conflict under the same generator's index, signed with another key, is dropped.
	forged := testSignedEndorsement(t, testBlockID(t, "fork"), uint32(conflictHeight), parentID, forgerSK)
	require.NoError(t, a.routeBlockEndorsement(forged, gi, parentID))
	assert.Empty(t, pool.ConflictEndorsements(), "badly signed conflict must not be recorded")
	assert.Len(t, actions.sentEndorsements, 1, "badly signed conflict must not be forwarded")
	assert.Equal(t, 1, pool.Len(), "badly signed conflict must not evict the good endorsement")
}

func TestRouteBlockEndorsement_HeaderByHeightError(t *testing.T) {
	const roundFinalizedHeight proto.Height = 10
	errStorage := errors.New("storage failure")
	parentID := testBlockID(t, "parent")
	sk, pk := testBLSKeyPair(t, "endorser")
	gi := state.GeneratorInfo{Index: 1, BLSPublicKey: pk, Balance: 100}

	st := state.NewMockState(t)
	st.EXPECT().LastFinalizedHeight().Return(roundFinalizedHeight, nil)
	st.EXPECT().HeaderByHeight(roundFinalizedHeight).Return(nil, errStorage)
	actions := &recordingActions{}
	a, pool := newTestNGState(t, st, actions)

	e := testSignedEndorsement(t, testBlockID(t, "canonical"), uint32(roundFinalizedHeight), parentID, sk)
	assert.ErrorIs(t, a.routeBlockEndorsement(e, gi, parentID), errStorage)
	assert.Equal(t, 0, pool.Len())
	assert.Empty(t, pool.ConflictEndorsements())
	assert.Empty(t, actions.sentEndorsements)
}
