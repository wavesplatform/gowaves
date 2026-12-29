package state

import (
	"math"
	"testing"

	"github.com/ccoveille/go-safecast/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

func (c *depositTestChain) newestIsCommitted(addr proto.WavesAddress, height proto.Height) bool {
	committed, err := c.state.NewestIsCommittedGenerator(addr, height)
	require.NoError(c.t, err)
	return committed
}

// committedAt applies the block of the given height, it must be the next one, and asks while the block is applied
// whether the address is a committed generator at each of the heights.
func (c *depositTestChain) committedAt(blockHeight proto.Height, addr proto.WavesAddress,
	heights ...proto.Height,
) []bool {
	c.addBlocksUpTo(blockHeight - 1)
	require.Equal(c.t, blockHeight-1, c.rwHeight())
	res := make([]bool, len(heights))
	c.addBlock(func(proto.BlockID) {
		for i, h := range heights {
			res[i] = c.newestIsCommitted(addr, h)
		}
	})
	return res
}

// TestNewestIsCommittedGenerator ports the isCommittedGenerator case of Scala GenerationPeriodFunctionsTest.
// The periods of the deposit test chain are [1, 11], [12, 21], [22, 31], [32, 41].
func TestNewestIsCommittedGenerator(t *testing.T) {
	c := newDepositTestChain(t, 1250*depositTestWaves)
	other := testGlobal.recipientInfo.addr

	c.addBlocksUpTo(2)
	require.NoError(t, c.commit()) // Height 3, commitment to the period [12, 21].

	// Blocks 4 to 11 are in the period [1, 11], the committed period is the next one.
	assert.Equal(t, []bool{true, true, false, false, false, false, false, false},
		c.committedAt(4, c.addr, 12, 21, 4, 1, 11, 22, 0, math.MaxUint64))
	assert.Equal(t, []bool{false}, c.committedAt(5, other, 12), "another address")
	assert.Equal(t, []bool{false}, c.committedAt(6, c.addr, math.MaxInt32), "the maximal Int")
	// The last block of the first period, which is one block longer than the others.
	assert.Equal(t, []bool{true, true, false, false}, c.committedAt(11, c.addr, 12, 21, 11, 22))

	// Block 12 starts the committed period.
	assert.Equal(t, []bool{true, true, true, false, false},
		c.committedAt(12, c.addr, 12, 21, 13, 11, 22), "the committed period is the current one")
	assert.Equal(t, []bool{true, true, false}, c.committedAt(21, c.addr, 12, 21, 22),
		"the last block of the committed period")

	// Block 22 makes the committed period the previous one.
	assert.Equal(t, []bool{false, false}, c.committedAt(22, c.addr, 12, 21), "the previous period")
	// Block 32 makes the committed period two periods back.
	assert.Equal(t, []bool{false, false}, c.committedAt(32, c.addr, 12, 21), "two periods back")
}

// TestNewestIsCommittedGeneratorWithoutDeterministicFinality checks that nobody is a committed generator while
// feature DeterministicFinality is neither activated nor approved.
func TestNewestIsCommittedGeneratorWithoutDeterministicFinality(t *testing.T) {
	state, stor := newGenerationPeriodTestState(t)
	stor.addBlock(t, blockID0)
	stor.flush(t)
	for _, h := range []proto.Height{0, 1, 2, 9, 10, math.MaxInt32} {
		committed, err := state.NewestIsCommittedGenerator(testGlobal.senderInfo.addr, h)
		require.NoError(t, err)
		assert.False(t, committed, "height %d", h)
	}
}

// TestNewestIsCommittedGeneratorApprovedDeterministicFinality checks that nobody is a committed generator before
// the future activation height of the approved feature DeterministicFinality, even for the heights for which
// generationPeriod already gives a period.
func TestNewestIsCommittedGeneratorApprovedDeterministicFinality(t *testing.T) {
	state, stor := newGenerationPeriodTestState(t)
	approvalHeight := stor.settings.ActivationWindowSize(1)
	futureActivationHeight := approvalHeight + stor.settings.ActivationWindowSize(approvalHeight)
	stor.addBlock(t, blockID0)
	err := stor.entities.features.approveFeature(int16(settings.DeterministicFinality),
		&approvedFeaturesRecord{approvalHeight}, blockID0)
	require.NoError(t, err)
	periodStart, err := safecast.Convert[uint32](futureActivationHeight)
	require.NoError(t, err)
	cm := generateCommitments(t, 1)[0]
	err = stor.entities.commitments.store(periodStart, cm.GeneratorPK, cm.EndorserPK, generateRandomDigest(t),
		blockID0)
	require.NoError(t, err)
	stor.flush(t)
	addr, err := proto.NewAddressFromPublicKey(stor.settings.AddressSchemeCharacter, cm.GeneratorPK)
	require.NoError(t, err)

	for _, h := range []proto.Height{approvalHeight, futureActivationHeight - 1, futureActivationHeight,
		futureActivationHeight + generationPeriodTestLength} {
		_, _, ok, pErr := state.NewestGenerationPeriodOf(h)
		require.NoError(t, pErr)
		committed, cErr := state.NewestIsCommittedGenerator(addr, h)
		require.NoError(t, cErr)
		assert.Equal(t, h >= futureActivationHeight, ok, "period of height %d", h)
		assert.False(t, committed, "height %d", h)
	}
}

// TestNewestIsCommittedGeneratorInTheSameBlock checks that a commitment of an earlier transaction of the block
// counts for the later transactions of the same block.
func TestNewestIsCommittedGeneratorInTheSameBlock(t *testing.T) {
	c := newDepositTestChain(t, 1250*depositTestWaves)
	c.addBlocksUpTo(2)
	var before, after bool
	c.addBlock(func(proto.BlockID) {
		before = c.newestIsCommitted(c.addr, 12)
	})
	err := c.commitAndThen(func(proto.BlockID) { // Height 4, commitment to the period [12, 21].
		after = c.newestIsCommitted(c.addr, 12)
	})
	require.NoError(t, err)
	assert.False(t, before)
	assert.True(t, after)
}

// TestNewestIsCommittedGeneratorBanned checks that a generator banned for conflicting endorsements is still
// a committed generator, as Scala committedGenerators ignores the bans.
func TestNewestIsCommittedGeneratorBanned(t *testing.T) {
	c := newDepositTestChain(t, 1250*depositTestWaves)
	c.addBlocksUpTo(2)
	require.NoError(t, c.commit()) // Height 3, commitment to the period [12, 21].
	c.addBlocksUpTo(13)

	var committed bool
	c.addBlock(func(id proto.BlockID) { // Height 14.
		height := c.rwHeight() + 1
		require.NoError(t, c.stor.entities.generators.banGenerator(0, height, id))
		gs, err := c.stor.entities.generators.generators(height)
		require.NoError(t, err)
		require.Len(t, gs.Generators, 1)
		require.Equal(t, height, gs.Generators[0].BanHeight)
		committed = c.newestIsCommitted(c.addr, height)
	})
	assert.True(t, committed)
	assert.Equal(t, []bool{true}, c.committedAt(15, c.addr, 21), "after the block with the ban")
}

// TestNewestIsCommittedGeneratorAfterRollback checks that a rollback of the state also drops the cached addresses of
// the committed generators.
func TestNewestIsCommittedGeneratorAfterRollback(t *testing.T) {
	const (
		commitmentHeight = 2
		periodStart      = wbChainPeriodEnd + 1
	)
	c := newCVChain(t)
	addr := c.generators[cvEndorser].addr
	isCommitted := func() bool {
		committed, err := c.sm.NewestIsCommittedGenerator(addr, periodStart)
		require.NoError(t, err)
		return committed
	}
	require.NoError(t, c.sm.RollbackToHeight(commitmentHeight, false))
	require.True(t, isCommitted())
	require.NoError(t, c.sm.RollbackToHeight(commitmentHeight-1, false))
	require.False(t, isCommitted())
}
