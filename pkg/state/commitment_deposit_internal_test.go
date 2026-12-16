package state

import (
	"crypto/rand"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

const (
	depositTestGenerationPeriod = 10
	depositTestWaves            = 1_00000000
	depositTestFee              = 10_000_000 // 0.1 WAVES, the fee of createCommitToGenerationWithProofs.
)

// depositTestChain applies empty blocks one by one to the mock state with a short generation period.
// The Deterministic Finality feature is activated at height 1, so generation periods start at heights 12, 22, 32...
// The generating balance window is 50 blocks at these heights.
type depositTestChain struct {
	t     *testing.T
	state *stateManager
	stor  *testStorageObjects
	th    *transactionHandler
	info  *checkerInfo
	addr  proto.WavesAddress
}

func newDepositTestChain(t *testing.T, initialBalance uint64) *depositTestChain {
	bs := settings.MustMainNetSettings()
	bs.GenerationPeriod = depositTestGenerationPeriod
	state, stor := createMockStateManager(t, bs)
	stor.rw.setProtobufActivated() // CommitToGeneration transactions are stored in protobuf format only.
	info := defaultCheckerInfo()
	info.blockchainHeight = 0
	cto := createCheckerTestObjectsWithStor(t, info, stor)
	c := &depositTestChain{
		t:     t,
		state: state,
		stor:  stor,
		th:    cto.th,
		info:  info,
		addr:  testGlobal.senderInfo.addr,
	}
	c.addBlock(func(id proto.BlockID) { // Height 1.
		c.stor.activateFeatureWithBlock(t, int16(settings.DeterministicFinality), id)
		c.stor.activateFeatureWithBlock(t, int16(settings.SmallerMinimalGeneratingBalance), id)
		c.stor.setWavesBalance(t, c.addr, balanceProfile{Balance: initialBalance}, id)
	})
	return c
}

// addBlock applies the next block: returns the deposits of the finished generation period and updates the generator
// set, as the state does before applying a block, then calls f.
// It repeats the steps of stateManager.blockchainHeightAction (resetDeposits) and stateManager.beforeAddingBlock
// (generators.initialize) in the same order; keep the two in sync.
func (c *depositTestChain) addBlock(f func(id proto.BlockID)) {
	blockchainHeight := c.rwHeight()
	var d crypto.Digest
	_, err := rand.Read(d[:])
	require.NoError(c.t, err)
	id := proto.NewBlockIDFromDigest(d) // Blocks after protobuf activation have digest IDs.
	c.stor.prepareAndStartBlock(c.t, id)
	if blockchainHeight > 0 {
		over, oErr := c.state.isGenerationPeriodOver(blockchainHeight)
		require.NoError(c.t, oErr)
		if over {
			require.NoError(c.t, c.state.resetDeposits(id, blockchainHeight))
		}
		err = c.stor.entities.generators.initialize(blockchainHeight, id, testGlobal.senderInfo.pk, c.info.currentTimestamp)
		require.NoError(c.t, err)
	}
	c.info.blockID = id
	c.info.blockchainHeight = blockchainHeight
	if f != nil {
		f(id)
	}
	c.stor.finishBlock(c.t, id)
	c.stor.flush(c.t)
}

func (c *depositTestChain) rwHeight() proto.Height {
	return c.stor.rw.recentHeight()
}

// addBlocksUpTo applies empty blocks until the blockchain height reaches the given height.
func (c *depositTestChain) addBlocksUpTo(height proto.Height) {
	for c.rwHeight() < height {
		c.addBlock(nil)
	}
}

// commit applies a block with a commitment to the next generation period. It returns the error of the check,
// the commitment is applied only if the check passes.
func (c *depositTestChain) commit() error {
	return c.commitAndThen(nil)
}

// commitAndThen applies a block with a commitment to the next generation period, as commit does. If the commitment
// is applied, it calls f before the block is finished, so f sees the state of a later transaction of the same block.
func (c *depositTestChain) commitAndThen(f func(id proto.BlockID)) error {
	var checkErr error
	c.addBlock(func(id proto.BlockID) {
		blockHeight := c.info.blockchainHeight + 1
		start, err := NextGenerationPeriodStart(1, blockHeight, depositTestGenerationPeriod)
		require.NoError(c.t, err)
		tx := createCommitToGenerationWithProofs(c.t, start)
		var checkerData txCheckerData
		checkerData, checkErr = c.th.checkTx(tx, c.info)
		if checkErr != nil {
			return
		}
		blockInfo := &proto.BlockInfo{Timestamp: c.info.currentTimestamp, Height: blockHeight}
		changes, err := c.th.createDiffTx(tx, newDifferInfo(blockInfo))
		require.NoError(c.t, err)
		pi := newPerformerInfo(c.info.blockchainHeight, c.info.blockID, proto.WavesAddress{}, checkerData)
		_, err = c.th.performTx(tx, pi, false, nil, true, changes.diff.balancesChanges())
		require.NoError(c.t, err)
		if f != nil {
			f(id)
		}
	})
	return checkErr
}

func (c *depositTestChain) effectiveBalance() uint64 {
	profile, err := c.stor.entities.balances.newestWavesBalance(c.addr.ID())
	require.NoError(c.t, err)
	eb, err := profile.effectiveBalanceUnchecked()
	require.NoError(c.t, err)
	return eb
}

func (c *depositTestChain) deposit() uint64 {
	profile, err := c.stor.entities.balances.newestWavesBalance(c.addr.ID())
	require.NoError(c.t, err)
	return profile.Deposit
}

func (c *depositTestChain) generatingBalance() uint64 {
	gb, err := c.stor.entities.balances.newestGeneratingBalance(c.addr.ID(), c.rwHeight())
	require.NoError(c.t, err)
	return gb
}

// TestCommitmentAfterReturnedDeposit checks that a generator, which committed in two periods in a row, can commit
// again after the first deposit is returned, while the balance reduced by two deposits is still in the generating
// balance window. Only the current balance pays the new deposit and the fee.
func TestCommitmentAfterReturnedDeposit(t *testing.T) {
	c := newDepositTestChain(t, 1250*depositTestWaves)

	c.addBlocksUpTo(2)
	require.NoError(t, c.commit()) // Height 3, commitment to the period starting at 12.
	assert.Equal(t, uint64(Deposit), c.deposit())
	assert.Equal(t, uint64(1149_90000000), c.effectiveBalance())

	c.addBlocksUpTo(12)
	require.NoError(t, c.commit()) // Height 13, commitment to the period starting at 22.
	assert.Equal(t, uint64(2*Deposit), c.deposit())
	assert.Equal(t, uint64(1049_80000000), c.effectiveBalance())

	c.addBlocksUpTo(21) // The last block of the period starting at 12, both deposits are locked.
	assert.Equal(t, uint64(2*Deposit), c.deposit())

	c.addBlock(nil) // Height 22, the deposit for the period starting at 12 is returned.
	assert.Equal(t, uint64(Deposit), c.deposit())
	assert.Equal(t, uint64(1149_80000000), c.effectiveBalance())
	// The balance with two deposits is still in the window.
	assert.Equal(t, uint64(1049_80000000), c.generatingBalance())

	require.NoError(t, c.commit()) // Height 23, commitment to the period starting at 32.
	assert.Equal(t, uint64(2*Deposit), c.deposit())
	assert.Equal(t, uint64(1049_70000000), c.effectiveBalance())
}

// TestCommitmentRejectedWithTwoDeposits checks that a generator can't commit in the next period if two deposits
// would leave less than the minimal generating balance.
func TestCommitmentRejectedWithTwoDeposits(t *testing.T) {
	c := newDepositTestChain(t, 1150*depositTestWaves)

	c.addBlocksUpTo(2)
	require.NoError(t, c.commit()) // Height 3, commitment to the period starting at 12.
	assert.Equal(t, uint64(Deposit), c.deposit())
	assert.Equal(t, uint64(1049_90000000), c.effectiveBalance())

	c.addBlocksUpTo(12)
	err := c.commit() // Height 13, commitment to the period starting at 22.
	assert.EqualError(t, err, "insufficient generating balance on account \"3P3p1SmQq78f1wf8mzUBr5BYWfxcwQJ4Fcz\": "+
		"have 94980000000, need at least 100000000000")
}

// TestDepositOfBannedGenerator checks that the deposit of a banned generator is released at the height after the ban,
// also if the generator is banned in the last block of a generation period, and the next period has commitments.
func TestDepositOfBannedGenerator(t *testing.T) {
	for _, tc := range []struct {
		name      string
		banHeight proto.Height
	}{
		{name: "in the middle of the period", banHeight: 20},
		{name: "in the last block of the period", banHeight: 21},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newDepositTestChain(t, 1250*depositTestWaves)
			c.addBlocksUpTo(2)
			require.NoError(t, c.commit()) // Height 3, commitment to the period starting at 12.
			c.addBlocksUpTo(12)
			require.NoError(t, c.commit()) // Height 13, commitment to the period starting at 22.

			c.addBlocksUpTo(tc.banHeight - 1)
			c.addBlock(func(id proto.BlockID) {
				require.NoError(t, c.stor.entities.generators.banGenerator(0, tc.banHeight, id))
			})
			assert.Equal(t, uint64(2*Deposit), c.deposit())

			c.addBlock(nil) // The deposit for the period starting at 12 is released.
			assert.Equal(t, uint64(Deposit), c.deposit())

			c.addBlocksUpTo(31) // The last block of the period starting at 22, its deposit is still locked.
			assert.Equal(t, uint64(Deposit), c.deposit())
			c.addBlock(nil) // Height 32, the deposit for the period starting at 22 is returned.
			assert.Zero(t, c.deposit())
		})
	}
}
