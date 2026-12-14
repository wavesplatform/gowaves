package state //nolint:testpackage // White-box tests of the unexported finalizer.

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/bls"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

// TestFinalizerCheckBlockFinalizationHeight checks the upper bound of the voting's finalized height.
//
// Note on the gowaves miner. A voting for a block at height h is formed by NGState.tryGetCurrentFinalizationVoting
// while the block at h is the top (liquid) block. Its FinalizedBlockHeight comes either from the good
// endorsements, which routeBlockEndorsement only accepts when they carry exactly storage.LastFinalizedHeight(),
// or, for conflict-only votings, from storage.LastFinalizedHeight() itself. LastFinalizedHeight returns the
// max of the stored finalized height and the fallback height (h-100, or 1 for h <= 100). A voting in block h
// finalizes h-1 only as a pending value, which is promoted when block h+1 is applied, so the stored finalized
// height seen while block h is on top is at most h-2. Therefore, in regular operation, the miner never forms
// a voting with the parent height h-1. It can do so only at h <= 2, where the fallback height 1 (genesis) is the
// parent, or right after a soft rollback to exactly the last finalized block F, which keeps F as the finalized
// height, so the votings of the next block F+1 would carry F, its parent height. In those cases
// tryGetCurrentFinalizationVoting skips the voting, because this check rejects it (as the Scala node does).
func TestFinalizerCheckBlockFinalizationHeight(t *testing.T) {
	const blockHeight proto.Height = 10

	to := createStorageObjects(t, true)
	blockID := genRandBlockID(t)
	to.addBlock(t, blockID)
	rec := generatorsRecord{
		Generators: []generator{
			{Balance: 1_000_0000_0000, AddressID: testGlobal.minerInfo.addr.ID()},
			{Balance: 1_000_0000_0000, AddressID: testGlobal.senderInfo.addr.ID()},
		},
		BlockGeneratorIndex: 0,
		PeriodStart:         1,
	}
	err := to.entities.generators.saveGeneratorsRecord(rec, blockHeight, blockID)
	require.NoError(t, err)
	to.flush(t)

	f := newFinalizer(to.entities.generators, to.entities.finality)

	for i, test := range []struct {
		blockHeight     proto.Height
		finalizedHeight proto.Height
		valid           bool
	}{
		{blockHeight: blockHeight, finalizedHeight: blockHeight - 2, valid: true}, // Grandparent, the highest allowed.
		{blockHeight: blockHeight, finalizedHeight: blockHeight - 1},              // Parent, rejected as by Scala node.
		{blockHeight: blockHeight, finalizedHeight: blockHeight},
		{blockHeight: blockHeight, finalizedHeight: blockHeight + 1},
		{blockHeight: 2, finalizedHeight: 1}, // Genesis is the parent of the block at height 2.
		{blockHeight: 2, finalizedHeight: 2},
		{blockHeight: 1, finalizedHeight: 0},
	} {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			voting := proto.FinalizationVoting{
				EndorserIndexes:      []uint32{1},
				FinalizedBlockHeight: test.finalizedHeight,
			}
			cErr := f.checkBlockFinalization(voting, test.blockHeight)
			if test.valid {
				assert.NoError(t, cErr)
			} else {
				assert.ErrorContains(t, cErr, fmt.Sprintf("finalized block height %d should be less than "+
					"parent block height %d", test.finalizedHeight, test.blockHeight-1))
			}
		})
	}
}

const (
	conflictsTestBlockHeight     proto.Height = 10
	conflictsTestFinalizedHeight proto.Height = conflictsTestBlockHeight - 2
	conflictsTestGenerators                   = 4
	conflictsTestGeneratorIndex               = 0
)

type conflictsFixture struct {
	to     *testStorageObjects
	f      *finalizer
	ids    []proto.BlockID // ids[h-1] is the ID of the block at height h.
	sks    []bls.SecretKey
	header *proto.BlockHeader
}

// newConflictsFixture builds a chain of the given length, a committed generators set with BLS keys for the block
// at height conflictsTestBlockHeight and the finalizer on top of it. The last block of the chain plays the role of
// the block being applied.
func newConflictsFixture(t *testing.T, chainLength int, balances []uint64) *conflictsFixture {
	require.GreaterOrEqual(t, chainLength, 2)
	to := createStorageObjects(t, true)
	to.activateFeature(t, int16(settings.DeterministicFinality)) // Adds blockID0 at height 1, activated at height 1.
	ids := append([]proto.BlockID{blockID0}, genRandBlockIDs(t, chainLength-1)...)
	for _, id := range ids[1:] {
		to.addBlock(t, id)
	}
	to.flush(t)
	blockID := ids[len(ids)-1]

	periodStart, err := CurrentGenerationPeriodStart(1, conflictsTestBlockHeight, to.settings.GenerationPeriod)
	require.NoError(t, err)
	sks := make([]bls.SecretKey, len(balances))
	gens := make([]generator, len(balances))
	for i, balance := range balances {
		_, wpk, kErr := crypto.GenerateKeyPair(fmt.Appendf(nil, "WAVES_%d", i))
		require.NoError(t, kErr)
		sk, kErr := bls.GenerateSecretKey(fmt.Appendf(nil, "BLS_%d", i))
		require.NoError(t, kErr)
		pk, kErr := sk.PublicKey()
		require.NoError(t, kErr)
		addr, aErr := proto.NewAddressFromPublicKey(to.settings.AddressSchemeCharacter, wpk)
		require.NoError(t, aErr)
		sErr := to.entities.commitments.store(periodStart, wpk, pk, generateRandomDigest(t), blockID)
		require.NoError(t, sErr)
		sks[i] = sk
		gens[i] = generator{Balance: balance, AddressID: addr.ID()}
	}
	rec := generatorsRecord{
		Generators:          gens,
		BlockGeneratorIndex: conflictsTestGeneratorIndex,
		PeriodStart:         periodStart,
	}
	require.NoError(t, to.entities.generators.saveGeneratorsRecord(rec, conflictsTestBlockHeight, blockID))
	to.flush(t)

	return &conflictsFixture{
		to:  to,
		f:   newFinalizer(to.entities.generators, to.entities.finality),
		ids: ids,
		sks: sks,
		header: &proto.BlockHeader{
			Version: proto.ProtobufBlockVersion,
			ID:      blockID,
			Parent:  ids[len(ids)-2],
		},
	}
}

// canonicalID returns the ID of the block at the given height.
func (fx *conflictsFixture) canonicalID(h uint32) proto.BlockID { return fx.ids[h-1] }

// endorsement returns an endorsement of a random block made by the generator with the given index and signed with
// the given secret key.
func (fx *conflictsFixture) endorsement(
	t *testing.T, index uint32, sk bls.SecretKey, height uint32, finalizedID proto.BlockID,
) proto.BlockEndorsement {
	e := proto.BlockEndorsement{
		EndorserIndex:        index,
		FinalizedBlockID:     finalizedID,
		FinalizedBlockHeight: height,
		EndorsedBlockID:      genRandBlockID(t),
	}
	msg, err := e.CryptoMessage().Bytes()
	require.NoError(t, err)
	e.Signature, err = bls.Sign(sk, msg)
	require.NoError(t, err)
	return e
}

// conflict returns a correctly signed endorsement by the generator with the given index.
func (fx *conflictsFixture) conflict(
	t *testing.T, index uint32, height uint32, finalizedID proto.BlockID,
) proto.BlockEndorsement {
	return fx.endorsement(t, index, fx.sks[index], height, finalizedID)
}

func (fx *conflictsFixture) bans(t *testing.T) map[uint32]uint64 {
	gs, err := fx.to.entities.generators.generators(conflictsTestBlockHeight)
	require.NoError(t, err)
	r := make(map[uint32]uint64)
	for i, g := range gs.Generators {
		if g.BanHeight != 0 {
			r[uint32(i)] = g.BanHeight // #nosec G115 - test generator set is tiny.
		}
	}
	return r
}

type finalityState struct {
	rec *finalizationRecord
	err error
}

func (fx *conflictsFixture) finalityState() finalityState {
	rec, err := fx.to.entities.finality.newestRecord()
	return finalityState{rec: rec, err: err}
}

func equalBalances(n int, balance uint64) []uint64 {
	r := make([]uint64, n)
	for i := range r {
		r[i] = balance
	}
	return r
}

func TestFinalizerProcessConflictingEndorsements(t *testing.T) {
	const (
		balance           = 1_000_0000_0000
		fullChain         = int(conflictsTestBlockHeight)
		validHeight       = uint32(5)
		aboveVotingHeight = uint32(conflictsTestFinalizedHeight + 1)
	)
	for _, test := range []struct {
		name        string
		chainLength int
		preBanned   []uint32 // Generators banned before the block is applied.
		conflicts   func(t *testing.T, fx *conflictsFixture) []proto.BlockEndorsement
		banned      []uint32
		err         string
	}{
		{
			name:        "endorsement of canonical block",
			chainLength: fullChain,
			conflicts: func(t *testing.T, fx *conflictsFixture) []proto.BlockEndorsement {
				return []proto.BlockEndorsement{fx.conflict(t, 1, validHeight, fx.canonicalID(validHeight))}
			},
			err: "does not conflict",
		},
		{
			name:        "endorsement of non-canonical block",
			chainLength: fullChain,
			conflicts: func(t *testing.T, fx *conflictsFixture) []proto.BlockEndorsement {
				return []proto.BlockEndorsement{fx.conflict(t, 1, validHeight, genRandBlockID(t))}
			},
			banned: []uint32{1},
		},
		{
			name:        "two endorsements of non-canonical blocks",
			chainLength: fullChain,
			conflicts: func(t *testing.T, fx *conflictsFixture) []proto.BlockEndorsement {
				h := uint32(conflictsTestFinalizedHeight)
				return []proto.BlockEndorsement{
					fx.conflict(t, 1, validHeight, genRandBlockID(t)),
					fx.conflict(t, 3, h, genRandBlockID(t)),
				}
			},
			banned: []uint32{1, 3},
		},
		{
			name:        "endorsement height above voting finalized height",
			chainLength: fullChain,
			conflicts: func(t *testing.T, fx *conflictsFixture) []proto.BlockEndorsement {
				return []proto.BlockEndorsement{fx.conflict(t, 1, aboveVotingHeight, genRandBlockID(t))}
			},
			err: "out of range [1, 8]",
		},
		{
			name:        "endorsement height zero",
			chainLength: fullChain,
			conflicts: func(t *testing.T, fx *conflictsFixture) []proto.BlockEndorsement {
				return []proto.BlockEndorsement{fx.conflict(t, 1, 0, genRandBlockID(t))}
			},
			err: "out of range [1, 8]",
		},
		{
			name:        "endorsement of non-canonical block at genesis height",
			chainLength: fullChain,
			conflicts: func(t *testing.T, fx *conflictsFixture) []proto.BlockEndorsement {
				return []proto.BlockEndorsement{fx.conflict(t, 1, 1, genRandBlockID(t))}
			},
			banned: []uint32{1},
		},
		{
			// The chain is shorter than the voting finalized height, so there is no block at the endorsement height,
			// even though the height is within the voting bound.
			name:        "no block at endorsement height",
			chainLength: int(validHeight) + 1,
			conflicts: func(t *testing.T, fx *conflictsFixture) []proto.BlockEndorsement {
				return []proto.BlockEndorsement{fx.conflict(t, 1, validHeight+2, genRandBlockID(t))}
			},
			err: "no block at height 7",
		},
		{
			name:        "endorsement by block generator",
			chainLength: fullChain,
			conflicts: func(t *testing.T, fx *conflictsFixture) []proto.BlockEndorsement {
				return []proto.BlockEndorsement{
					fx.conflict(t, conflictsTestGeneratorIndex, validHeight, genRandBlockID(t)),
				}
			},
			err: "is made by block generator",
		},
		{
			name:        "invalid signature",
			chainLength: fullChain,
			conflicts: func(t *testing.T, fx *conflictsFixture) []proto.BlockEndorsement {
				return []proto.BlockEndorsement{fx.endorsement(t, 1, fx.sks[2], validHeight, genRandBlockID(t))}
			},
			err: "invalid signature of conflicting endorsement with index 1",
		},
		{
			name:        "second of two endorsements is invalid",
			chainLength: fullChain,
			conflicts: func(t *testing.T, fx *conflictsFixture) []proto.BlockEndorsement {
				return []proto.BlockEndorsement{
					fx.conflict(t, 1, validHeight, genRandBlockID(t)),
					fx.endorsement(t, 2, fx.sks[3], validHeight, genRandBlockID(t)),
				}
			},
			err: "invalid signature of conflicting endorsement with index 2",
		},
		{
			name:        "second of two endorsements is made by already banned generator",
			chainLength: fullChain,
			preBanned:   []uint32{2},
			conflicts: func(t *testing.T, fx *conflictsFixture) []proto.BlockEndorsement {
				return []proto.BlockEndorsement{
					fx.conflict(t, 1, validHeight, genRandBlockID(t)),
					fx.conflict(t, 2, validHeight, genRandBlockID(t)),
				}
			},
			err: "conflicting endorsement with index 2 is made by already banned generator",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fx := newConflictsFixture(t, test.chainLength, equalBalances(conflictsTestGenerators, balance))
			expected := make(map[uint32]uint64, len(test.preBanned)+len(test.banned))
			for _, i := range test.preBanned {
				require.NoError(t, fx.to.entities.generators.banGenerator(i, conflictsTestBlockHeight, fx.header.ID))
				expected[i] = conflictsTestBlockHeight
			}
			voting := proto.FinalizationVoting{
				FinalizedBlockHeight: conflictsTestFinalizedHeight,
				ConflictEndorsements: test.conflicts(t, fx),
			}
			before := fx.finalityState()
			err := fx.f.processBlockFinalization(voting, fx.header, conflictsTestBlockHeight)
			// Block generator's balance alone is below 2/3 of the total, so pending finalization never changes.
			assert.Equal(t, before, fx.finalityState())
			if test.err != "" {
				assert.ErrorContains(t, err, test.err)
				assert.Equal(t, expected, fx.bans(t), "no generator must be banned by a rejected block")
				return
			}
			require.NoError(t, err)
			for _, i := range test.banned {
				expected[i] = conflictsTestBlockHeight
			}
			assert.Equal(t, expected, fx.bans(t))
		})
	}
}

// TestFinalizerSoloFinalizationWithHonestEndorsements checks that a block generator with a minority balance cannot
// finalize a block alone by listing honest endorsements, seen on the network, as conflicting ones. Before conflicting
// endorsements were validated against the canonical chain, such a block banned all honest generators, which shrank
// the total generation balance down to the block generator's own balance and finalized the parent block.
func TestFinalizerSoloFinalizationWithHonestEndorsements(t *testing.T) {
	const (
		minorityBalance = 1_000_0000_0000
		majorityBalance = 3 * minorityBalance
	)
	// Block generator (index 0) holds 1/10 of the total generation balance.
	balances := []uint64{minorityBalance, majorityBalance, majorityBalance, majorityBalance}
	finalizedHeight := uint32(conflictsTestFinalizedHeight)

	// honest returns an endorsement that an honest generator broadcasts for the parent of the block being applied:
	// it carries the canonical block at the last finalized height.
	honest := func(t *testing.T, fx *conflictsFixture, index uint32) proto.BlockEndorsement {
		e := proto.BlockEndorsement{
			EndorserIndex:        index,
			FinalizedBlockID:     fx.canonicalID(finalizedHeight),
			FinalizedBlockHeight: finalizedHeight,
			EndorsedBlockID:      fx.header.Parent,
		}
		msg, err := e.CryptoMessage().Bytes()
		require.NoError(t, err)
		e.Signature, err = bls.Sign(fx.sks[index], msg)
		require.NoError(t, err)
		return e
	}

	t.Run("honest endorsements listed as conflicts", func(t *testing.T) {
		fx := newConflictsFixture(t, int(conflictsTestBlockHeight), balances)
		voting := proto.FinalizationVoting{
			FinalizedBlockHeight: conflictsTestFinalizedHeight,
			ConflictEndorsements: []proto.BlockEndorsement{honest(t, fx, 1), honest(t, fx, 2), honest(t, fx, 3)},
		}
		before := fx.finalityState()
		err := fx.f.processBlockFinalization(voting, fx.header, conflictsTestBlockHeight)
		assert.ErrorContains(t, err, "conflicting endorsement with index 1 does not conflict")
		assert.Empty(t, fx.bans(t), "honest generators must not be banned")
		assert.Equal(t, before, fx.finalityState(), "pending finalization must not change")
	})

	// Control case: when the other generators really endorsed conflicting blocks, they are banned and excluded from
	// the total generation balance (as in Scala node), so the block generator alone finalizes the parent block.
	t.Run("real conflicts", func(t *testing.T) {
		fx := newConflictsFixture(t, int(conflictsTestBlockHeight), balances)
		voting := proto.FinalizationVoting{
			FinalizedBlockHeight: conflictsTestFinalizedHeight,
			ConflictEndorsements: []proto.BlockEndorsement{
				fx.conflict(t, 1, finalizedHeight, genRandBlockID(t)),
				fx.conflict(t, 2, finalizedHeight, genRandBlockID(t)),
				fx.conflict(t, 3, finalizedHeight, genRandBlockID(t)),
			},
		}
		require.NoError(t, fx.f.processBlockFinalization(voting, fx.header, conflictsTestBlockHeight))
		expected := map[uint32]uint64{
			1: conflictsTestBlockHeight, 2: conflictsTestBlockHeight, 3: conflictsTestBlockHeight,
		}
		assert.Equal(t, expected, fx.bans(t))
		rec, err := fx.to.entities.finality.newestRecord()
		require.NoError(t, err)
		assert.Equal(t, conflictsTestBlockHeight-1, rec.PendingBlockHeight)
	})
}
