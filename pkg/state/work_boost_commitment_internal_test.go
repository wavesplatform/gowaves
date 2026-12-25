package state

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/proto"
)

// TestWorkBoostOfCommitment checks that the boost is applied to the balance that is left after the deposit and the fee.
// The minimal generating balance is 1000 WAVES, the deposit is 100 WAVES and the fee is 0.1 WAVES, so a commitment
// reduces the steady balance of 1050 WAVES to 949.9 WAVES.
func TestWorkBoostOfCommitment(t *testing.T) {
	const (
		steady     = 1050 * wbChainWaves
		secondLast = wbChainPeriodEnd + workBoostTestPeriod // The last height of the second generation period.
	)
	sender := wbAccount{pk: testGlobal.senderInfo.pk, addr: testGlobal.senderInfo.addr}
	other := newWBAccount(t, "first")
	insufficient := func(have string) string {
		return "insufficient generating balance on account \"" + sender.addr.String() + "\": have " + have +
			", need at least 100000000000"
	}
	for _, tc := range []struct {
		name        string
		window      uint64 // The balance at the beginning of the generating balance window.
		now         uint64 // The balance before the commitment.
		work        []wbWork
		sameBlock   bool // The work is recorded by the block with the commitment, otherwise by the second block.
		blockHeight proto.Height
		err         string
	}{
		{name: "no work", window: steady, now: steady, blockHeight: wbChainPeriodEnd + 1,
			err: insufficient("94990000000")},
		{name: "enough work", window: steady, now: steady, work: []wbWork{{sender, 1}, {other, 19}},
			blockHeight: wbChainPeriodEnd + 1},
		// 949.9 * 1.05 = 997.395, but the boosted balance without the deposit and the fee is 1050 * 1.05 - 100.1 = 1002.4.
		{name: "boost of the reduced balance", window: steady, now: steady, work: []wbWork{{sender, 1}, {other, 39}},
			blockHeight: wbChainPeriodEnd + 1, err: insufficient("99739500000")},
		{name: "boost of the balance in the window", window: 980 * wbChainWaves, now: 5000 * wbChainWaves,
			work: []wbWork{{sender, 1}, {other, 39}}, blockHeight: wbChainPeriodEnd + 1},
		{name: "not enough boost of the balance in the window", window: 900 * wbChainWaves, now: 5000 * wbChainWaves,
			work: []wbWork{{sender, 1}, {other, 39}}, blockHeight: wbChainPeriodEnd + 1,
			err: insufficient("94500000000")},
		// The work period is chosen by the block after the one with the commitment.
		{name: "block before the last one of the first period", window: steady, now: steady,
			work: []wbWork{{sender, 1}}, blockHeight: wbChainPeriodEnd - 1, err: insufficient("94990000000")},
		{name: "last block of the first period", window: steady, now: steady,
			work: []wbWork{{sender, 1}}, blockHeight: wbChainPeriodEnd},
		{name: "work of the same block", window: steady, now: steady,
			work: []wbWork{{sender, 1}}, sameBlock: true, blockHeight: wbChainPeriodEnd},
		{name: "block before the last one of the second period", window: steady, now: steady,
			work: []wbWork{{sender, 1}}, blockHeight: secondLast - 1},
		{name: "last block of the second period", window: steady, now: steady,
			work: []wbWork{{sender, 1}}, blockHeight: secondLast, err: insufficient("94990000000")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newWBChain(t, createStorageObjectsWithOptions(t, testStorageObjectsOptions{
				Amend: true, Settings: wbChainSettings(t),
			}))
			c.addBlock(func(id proto.BlockID) { // Height 2.
				c.stor.setWavesBalance(t, sender.addr, balanceProfile{Balance: tc.window}, id)
				if !tc.sameBlock {
					c.putWork(id, c.registry, tc.work...)
				}
			})
			c.advanceTo(tc.blockHeight - 1)
			c.addUnflushedBlock(func(id proto.BlockID) {
				c.stor.setWavesBalance(t, sender.addr, balanceProfile{Balance: tc.now}, id)
				if tc.sameBlock {
					c.putWork(id, c.registry, tc.work...)
				}
				info := defaultCheckerInfo()
				info.blockID = id
				info.blockchainHeight = tc.blockHeight - 1
				checker := createCheckerTestObjectsWithStor(t, info, c.stor)
				start, err := NextGenerationPeriodStart(1, tc.blockHeight, workBoostTestPeriod)
				require.NoError(t, err)
				tx := createCommitToGenerationWithProofsBy(t, testGlobal.senderInfo, start, &testGlobal.senderInfo.pk)
				_, err = checker.tc.checkCommitToGenerationWithProofs(tx, info)
				if tc.err == "" {
					assert.NoError(t, err)
				} else {
					assert.EqualError(t, err, tc.err)
				}
			})
		})
	}
}
