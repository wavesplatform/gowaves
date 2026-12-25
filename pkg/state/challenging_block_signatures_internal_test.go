package state

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/ride/compiler"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

// cbChain is a chain, the next block of which can challenge another one.
type cbChain struct {
	*fiChain
	challenger chainAccount
	challenged wkAccount
	victim     wkAccount // A funded account, transactions are forged on its behalf.
	weak       wkAccount // A funded account with a weak key.
	pauper     wkAccount // An account without a balance.
	scripted   wkAccount // A funded account with a verifier that allows everything.
	recipient  wkAccount
}

func newCBChain(t *testing.T) *cbChain {
	const newFieldsHeight = 4 // The least height of a block with a challenged header.
	c := &cbChain{
		challenger: newChainAccount(t, "challenger"),
		challenged: newStrongAccount(t, "challenged"),
		victim:     newStrongAccount(t, "victim"),
		weak:       newWeakAccount(t, "0000000000000000000000000000000000000000000000000000000000000000"),
		pauper:     newStrongAccount(t, "pauper"),
		scripted:   newStrongAccount(t, "scripted"),
		recipient:  newStrongAccount(t, "recipient"),
	}
	c.fiChain = newFIChainWithOptions(t, fiChainOptions{
		configure: func(sets *settings.BlockchainSettings) {
			sets.LightNodeBlockFieldsAbsenceInterval = newFieldsHeight - 1
			for _, f := range []settings.Feature{
				settings.NG, settings.SmartAccounts, settings.Ride4DApps, settings.RideV5, settings.RideV6,
			} {
				sets.PreactivatedFeatures = append(sets.PreactivatedFeatures, int16(f))
			}
		},
		balances: map[proto.WavesAddress]uint64{
			c.challenger.addr: wkGeneratorBalance,
			c.challenged.addr: wkGeneratorBalance,
			c.victim.addr:     wkInitialBalance,
			c.weak.addr:       wkInitialBalance,
			c.scripted.addr:   wkInitialBalance,
		},
	}, 1, settings.LightNode)
	require.NoError(t, c.apply(c.mineBlock(blockTemplate{
		miner: c.miner, transactions: proto.Transactions{c.setScript(c.scripted, wkFee)},
	})))
	require.NoError(t, c.apply(c.mine()))
	require.Equal(t, proto.Height(newFieldsHeight-1), c.height())
	return c
}

func (c *cbChain) transfer(from wkAccount, fee, nonce uint64) proto.Transaction {
	const version, amount = 3, 1
	top, err := c.sm.HeaderByHeight(c.height())
	require.NoError(c.t, err)
	waves := proto.NewOptionalAssetWaves()
	return from.signTx(c.t, proto.NewUnsignedTransferWithProofs(version, from.pk, waves, waves, top.Timestamp+nonce,
		amount, fee, proto.NewRecipientFromAddress(c.recipient.addr), nil))
}

// withFillers adds transactions with valid signatures that are elided because the sender has no balance. There are
// enough of them for the verifier of blocks to finish with an error of the previous tasks while they are processed.
func (c *cbChain) withFillers(txs ...proto.Transaction) proto.Transactions {
	const fillers = 300
	for i := range uint64(fillers) {
		txs = append(txs, c.transfer(c.pauper, wkFee, i))
	}
	return txs
}

func (c *cbChain) transferWithSig(from wkAccount) proto.Transaction {
	const amount = 1
	top, err := c.sm.HeaderByHeight(c.height())
	require.NoError(c.t, err)
	waves := proto.NewOptionalAssetWaves()
	return from.signTx(c.t, proto.NewUnsignedTransferWithSig(from.pk, waves, waves, top.Timestamp, amount, wkFee,
		proto.NewRecipientFromAddress(c.recipient.addr), nil))
}

// setScript makes a valid transaction that sets a verifier that allows everything.
func (c *cbChain) setScript(from wkAccount, fee uint64) proto.Transaction {
	const version = 2
	top, err := c.sm.HeaderByHeight(c.height())
	require.NoError(c.t, err)
	script, errs := compiler.Compile(`
		{-# STDLIB_VERSION 5 #-}
		{-# CONTENT_TYPE EXPRESSION #-}
		{-# SCRIPT_TYPE ACCOUNT #-}
		true`, false, true)
	require.NoError(c.t, errors.Join(errs...))
	return from.signTx(c.t, proto.NewUnsignedSetScriptWithProofs(version, from.pk, script, fee, top.Timestamp))
}

// unaffordableSetScript makes a valid SetScript transaction that is elided because its fee is too big for the sender.
func (c *cbChain) unaffordableSetScript(from wkAccount) proto.Transaction {
	return c.setScript(from, 2*wkInitialBalance)
}

func (c *cbChain) requireRejected(b *proto.Block, expectedErr string) {
	c.t.Helper()
	height := c.height()
	require.ErrorContains(c.t, c.apply(b), expectedErr)
	require.Equal(c.t, height, c.height())
}

// withBrokenSignature returns the same account, but its signatures are invalid.
func (a wkAccount) withBrokenSignature() wkAccount {
	a.sign = func(*testing.T, []byte) crypto.Signature { return crypto.Signature{1, 2, 3} }
	return a
}

// TestChallengingBlockWithInvalidSignaturesIsRejected checks that a transaction with an invalid signature makes
// a block with a challenged header invalid. The original block is invalid with it too, whatever its state hash is, so
// the Scala node rejects the challenge.
func TestChallengingBlockWithInvalidSignaturesIsRejected(t *testing.T) {
	const sigErr = "signature verification failed"
	exchange := func(c *cbChain, buyer, seller, matcher wkAccount) proto.Transaction {
		top, err := c.sm.HeaderByHeight(c.height())
		require.NoError(c.t, err)
		orders := wkOrders{version: proto.OrderVersionV3, buyer: buyer, seller: seller, matcher: matcher}
		return orders.exchange(c.t, crypto.MustFastHash([]byte("asset")), top.Timestamp+1)
	}
	for _, tc := range []struct {
		name string
		txs  func(c *cbChain) []proto.Transaction
		err  string
	}{
		{"invalid signature", func(c *cbChain) []proto.Transaction {
			return []proto.Transaction{c.transfer(c.victim.withBrokenSignature(), wkFee, 0)}
		}, sigErr},
		{"weak key", func(c *cbChain) []proto.Transaction {
			return []proto.Transaction{c.transfer(c.weak, wkFee, 0)}
		}, wkWeakKeyError},
		{"matcher", func(c *cbChain) []proto.Transaction {
			return []proto.Transaction{exchange(c, c.pauper, c.pauper, c.victim.withBrokenSignature())}
		}, sigErr},
		{"first order", func(c *cbChain) []proto.Transaction {
			return []proto.Transaction{exchange(c, c.victim.withBrokenSignature(), c.pauper, c.recipient)}
		}, "first Order " + sigErr},
		{"second order", func(c *cbChain) []proto.Transaction {
			return []proto.Transaction{exchange(c, c.pauper, c.weak, c.recipient)}
		}, "second Order " + sigErr},
		{"set script of another account", func(c *cbChain) []proto.Transaction {
			return []proto.Transaction{
				c.unaffordableSetScript(c.recipient), c.transfer(c.victim.withBrokenSignature(), wkFee, 0),
			}
		}, sigErr},
		{"set script of matcher only", func(c *cbChain) []proto.Transaction {
			return []proto.Transaction{
				c.unaffordableSetScript(c.recipient),
				exchange(c, c.victim.withBrokenSignature(), c.pauper, c.recipient),
			}
		}, "first Order " + sigErr},
		{"set script itself", func(c *cbChain) []proto.Transaction {
			return []proto.Transaction{c.unaffordableSetScript(c.weak), c.transfer(c.weak, wkFee, 0)}
		}, wkWeakKeyError},
		{"set script after transaction", func(c *cbChain) []proto.Transaction {
			return []proto.Transaction{
				c.transfer(c.victim.withBrokenSignature(), wkFee, 0), c.unaffordableSetScript(c.victim),
			}
		}, sigErr},
		{"signature of scripted account", func(c *cbChain) []proto.Transaction {
			return []proto.Transaction{c.transferWithSig(c.scripted)}
		}, lsTxError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCBChain(t)
			b := newChallengingBlock(t, c.fiChain, c.challenger, c.challenged, c.withFillers(tc.txs(c)...))
			c.requireRejected(b, tc.err)
		})
	}
}

// TestChallengingBlockElidesTransactionAfterSetScript checks that a transaction with an unacceptable signature is
// elided if its sender sets a script before it in the same block. The result of SetScript in the original block can
// differ, so the transaction could be valid there, although SetScript is elided in the challenging block.
func TestChallengingBlockElidesTransactionAfterSetScript(t *testing.T) {
	for _, tc := range []struct {
		name string
		txs  func(c *cbChain) (proto.Transaction, proto.Transaction)
	}{
		{"invalid signature", func(c *cbChain) (proto.Transaction, proto.Transaction) {
			return c.unaffordableSetScript(c.victim), c.transfer(c.victim.withBrokenSignature(), wkFee, 0)
		}},
		{"signature of scripted account", func(c *cbChain) (proto.Transaction, proto.Transaction) {
			return c.unaffordableSetScript(c.scripted), c.transferWithSig(c.scripted)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCBChain(t)
			height := c.height()
			setScript, tx := tc.txs(c)
			b := newChallengingBlock(t, c.fiChain, c.challenger, c.challenged, c.withFillers(setScript, tx))
			require.NoError(t, c.apply(b))
			require.Equal(t, height+1, c.height())

			txID, err := tx.GetID(proto.CustomNetScheme)
			require.NoError(t, err)
			_, status, err := c.sm.TransactionByIDWithStatus(txID)
			require.NoError(t, err)
			require.Equal(t, proto.TransactionElided, status)
			balance, err := c.sm.WavesBalance(proto.NewRecipientFromAddress(c.recipient.addr))
			require.NoError(t, err)
			require.Zero(t, balance)
		})
	}
}

// TestLightNodeTakesNoFeesOfElidedTransactions checks that the fees of elided transactions are not paid to the next
// generator when a block is applied with its snapshot, the same as when its transactions are executed.
func TestLightNodeTakesNoFeesOfElidedTransactions(t *testing.T) {
	c := newCBChain(t)
	height := c.height()
	b := newChallengingBlock(t, c.fiChain, c.challenger, c.challenged, c.withFillers())
	require.NoError(t, c.apply(b))
	snapshot, err := c.sm.SnapshotsAtHeight(height + 1)
	require.NoError(t, err)
	next := c.mine()
	nextHash, err := c.sm.CreateNextSnapshotHash(next)
	require.NoError(t, err)
	next.StateHash = &nextHash
	c.sign(next, c.miner)

	require.NoError(t, c.sm.RollbackToHeight(height, false))
	_, err = c.sm.AddDeserializedBlocksWithSnapshots([]*proto.Block{b}, []*proto.BlockSnapshot{&snapshot})
	require.NoError(t, err)
	_, err = c.sm.AddDeserializedBlocksWithSnapshots([]*proto.Block{next}, []*proto.BlockSnapshot{{}})
	require.NoError(t, err)
	require.Equal(t, height+2, c.height())
}

// TestChallengingBlockWithElidedTransactionsIsVerified checks that the errors that make the whole block invalid are
// not taken for the errors of its transactions.
func TestChallengingBlockWithElidedTransactionsIsVerified(t *testing.T) {
	t.Run("signature of block", func(t *testing.T) {
		c := newCBChain(t)
		b := newChallengingBlock(t, c.fiChain, c.challenger, c.challenged, c.withFillers())
		b.BlockSignature = crypto.Signature{1, 2, 3}
		c.requireRejected(b, wkInvalidBlockSigErr)
	})
	t.Run("signature of challenged header", func(t *testing.T) {
		c := newCBChain(t)
		b := newChallengingBlock(t, c.fiChain, c.challenger, c.challenged, c.withFillers())
		b.ChallengedHeader.BlockSignature = crypto.Signature{1, 2, 3}
		c.sign(b, c.challenger)
		c.requireRejected(b, wkInvalidBlockSigErr)
	})
	t.Run("weak key of challenged header", func(t *testing.T) {
		c := newCBChain(t)
		b := newChallengingBlock(t, c.fiChain, c.challenger, c.weak, c.withFillers())
		c.requireRejected(b, wkInvalidBlockSigErr)
	})
	t.Run("invalid data of transaction", func(t *testing.T) { // Scala node can't even parse such a block.
		c := newCBChain(t)
		b := newChallengingBlock(t, c.fiChain, c.challenger, c.challenged,
			c.withFillers(c.transfer(c.victim, 0, 0)))
		c.requireRejected(b, "fee should be positive")
	})
}
