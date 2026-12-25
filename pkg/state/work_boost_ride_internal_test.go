package state

import (
	"errors"
	"fmt"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/ride/compiler"
	"github.com/wavesplatform/gowaves/pkg/settings"
	"github.com/wavesplatform/gowaves/pkg/types"
)

// TestWorkBoostEntriesChangedByScript checks that entries changed by a running script replace the entries of the state.
func TestWorkBoostEntriesChangedByScript(t *testing.T) {
	const height = workBoostTestNextPeriodStart
	workKey := fmt.Sprintf("work:%d:%s", workBoostTestFirstPeriodStart, testGlobal.senderInfo.addr)
	totalKey := fmt.Sprintf("work:total:%d", workBoostTestFirstPeriodStart)
	type entries map[string]proto.DataEntry
	for _, tc := range []struct {
		name     string
		changes  entries
		other    bool // The changes are made by another account.
		expected uint64
	}{
		{name: "nothing", expected: 1500},
		{name: "work", changes: entries{workKey: &proto.IntegerDataEntry{Key: workKey, Value: 2}}, expected: 2000},
		{name: "total", changes: entries{totalKey: &proto.IntegerDataEntry{Key: totalKey, Value: 2}}, expected: 2000},
		{name: "both", changes: entries{
			workKey:  &proto.IntegerDataEntry{Key: workKey, Value: 5},
			totalKey: &proto.IntegerDataEntry{Key: totalKey, Value: 5},
		}, expected: 3000},
		{name: "deleted work", changes: entries{workKey: &proto.DeleteDataEntry{Key: workKey}}, expected: 1000},
		{name: "deleted total", changes: entries{totalKey: &proto.DeleteDataEntry{Key: totalKey}}, expected: 1000},
		{name: "string total", changes: entries{totalKey: &proto.StringDataEntry{Key: totalKey, Value: "2"}},
			expected: 1000},
		{name: "entries of another account", other: true, changes: entries{
			workKey:  &proto.IntegerDataEntry{Key: workKey, Value: 5},
			totalKey: &proto.DeleteDataEntry{Key: totalKey},
		}, expected: 1500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			to := createWorkBoostTestObjects(t)
			to.activate(t, settings.DeterministicFinality, workBoostTestFinalityHeight)
			to.activate(t, settings.ProvenInference, workBoostTestFinalityHeight)
			to.recordWork(t, to.registry, workBoostTestFirstPeriodStart, 4)
			var changed types.ChangedDataEntryGetter = func(
				addr proto.WavesAddress, key string,
			) (proto.DataEntry, bool) {
				if (addr == to.registry) == tc.other {
					return nil, false
				}
				entry, ok := tc.changes[key]
				return entry, ok
			}
			work, err := to.boost.newestWorkAt(height, changed)
			require.NoError(t, err)
			boosted, err := work.boost(to.first.ID(), workBoostTestBalance)
			require.NoError(t, err)
			assert.Equal(t, tc.expected, boosted)
			assert.EqualValues(t, 1500, to.newestBoosted(t, to.first, height), "the state is not changed")
		})
	}
}

const (
	wbRideInitial  = 1000 * wbChainWaves
	wbRideTransfer = 100 * wbChainWaves
)

// The verifier compares the generating balance of the sender with the attachment of the transfer.
const wbRideVerifier = `
{-# STDLIB_VERSION 5 #-}
{-# CONTENT_TYPE EXPRESSION #-}
{-# SCRIPT_TYPE ACCOUNT #-}
match tx {
  case t: TransferTransaction =>
    toString(wavesBalance(addressFromPublicKey(t.senderPublicKey)).generating) == toUtf8String(value(t.attachment))
  case _ => false
}`

// The dApp is the registry. It has a quarter of the recorded work until the function "change" doubles its share.
const wbRideDApp = `
{-# STDLIB_VERSION 5 #-}
{-# CONTENT_TYPE DAPP #-}
{-# SCRIPT_TYPE ACCOUNT #-}

@Callable(i)
func call() = {
  strict before = wavesBalance(this).generating
  strict r = invoke(this, "change", [], [])
  strict after = wavesBalance(this).generating
  [IntegerEntry("before", before), IntegerEntry("after", after)]
}

@Callable(i)
func change() = [
  IntegerEntry("work:total:1", 2),
  ScriptTransfer(i.originCaller, 10000000000, unit)
]`

// wbRideChain is a chain with an account with a verifier and with the registry dApp.
type wbRideChain struct {
	*fiChain
	registry chainAccount
	verified chainAccount // The account with the verifier.
	caller   chainAccount
}

func newWBRideChain(t *testing.T, activated ...settings.Feature) *wbRideChain {
	registry := newChainAccount(t, "registry")
	c := &wbRideChain{
		registry: registry,
		verified: newChainAccount(t, "verified"),
		caller:   newChainAccount(t, "caller"),
	}
	c.fiChain = newFIChainWithOptions(t, fiChainOptions{
		configure: func(sets *settings.BlockchainSettings) {
			sets.GenerationPeriod = workBoostTestPeriod
			sets.HearthRegistryAddress = &registry.addr
			sets.LightNodeBlockFieldsAbsenceInterval = 1000 // No state hashes in the blocks of the test.
			for _, f := range []settings.Feature{
				settings.NG, settings.SmartAccounts, settings.DataTransaction, settings.Ride4DApps, settings.RideV5,
				settings.RideV6,
			} {
				sets.PreactivatedFeatures = append(sets.PreactivatedFeatures, int16(f))
			}
		},
		balances: map[proto.WavesAddress]uint64{
			registry.addr: wbRideInitial, c.verified.addr: wbRideInitial, c.caller.addr: wbRideInitial,
		},
	}, 1, append(activated, settings.SmallerMinimalGeneratingBalance, settings.DeterministicFinality)...)

	ts := c.timestamp()
	work := proto.NewUnsignedDataWithProofs(2, registry.pk, proto.PriceConstant/100, ts)
	work.Entries = proto.DataEntries{
		&proto.IntegerDataEntry{Key: "work:1:" + registry.addr.String(), Value: 1},
		&proto.IntegerDataEntry{Key: "work:1:" + c.verified.addr.String(), Value: 3},
		&proto.IntegerDataEntry{Key: "work:total:1", Value: 4},
	}
	require.NoError(t, work.Sign(c.sets.AddressSchemeCharacter, registry.sk))
	c.mustApply(work, c.setScript(registry, wbRideDApp), c.setScript(c.verified, wbRideVerifier))
	return c
}

func (c *wbRideChain) timestamp() uint64 {
	top, err := c.sm.HeaderByHeight(c.height())
	require.NoError(c.t, err)
	return top.Timestamp
}

func (c *wbRideChain) setScript(a chainAccount, src string) proto.Transaction {
	script, errs := compiler.Compile(src, false, true)
	require.NoError(c.t, errors.Join(errs...))
	tx := proto.NewUnsignedSetScriptWithProofs(2, a.pk, script, proto.PriceConstant/100, c.timestamp())
	require.NoError(c.t, tx.Sign(c.sets.AddressSchemeCharacter, a.sk))
	return tx
}

func (c *wbRideChain) applyTxs(txs ...proto.Transaction) error {
	return c.apply(c.mineBlock(blockTemplate{miner: c.miner, transactions: txs}))
}

func (c *wbRideChain) mustApply(txs ...proto.Transaction) {
	c.t.Helper()
	require.NoError(c.t, c.applyTxs(txs...))
}

func (c *wbRideChain) advanceTo(height proto.Height) {
	for c.height() < height {
		c.mustApply()
	}
}

func (c *wbRideChain) balance(a chainAccount) uint64 {
	b, err := c.sm.WavesBalance(proto.NewRecipientFromAddress(a.addr))
	require.NoError(c.t, err)
	return b
}

// transfer makes a transfer that is allowed only if the generating balance of the sender is as expected.
func (c *wbRideChain) transfer(expected uint64) proto.Transaction {
	waves := proto.NewOptionalAssetWaves()
	tx := proto.NewUnsignedTransferWithProofs(3, c.verified.pk, waves, waves, c.timestamp(), 1, proto.PriceConstant/100,
		proto.NewRecipientFromAddress(c.caller.addr), proto.Attachment(strconv.FormatUint(expected, 10)))
	require.NoError(c.t, tx.Sign(c.sets.AddressSchemeCharacter, c.verified.sk))
	return tx
}

func (c *wbRideChain) invoke() proto.Transaction {
	tx := proto.NewUnsignedInvokeScriptWithProofs(2, c.caller.pk, proto.NewRecipientFromAddress(c.registry.addr),
		proto.NewFunctionCall("call", proto.Arguments{}), nil, proto.NewOptionalAssetWaves(), proto.PriceConstant/100,
		c.timestamp())
	require.NoError(c.t, tx.Sign(c.sets.AddressSchemeCharacter, c.caller.sk))
	return tx
}

func (c *wbRideChain) assertRegistryEntry(expected uint64, key string) {
	c.t.Helper()
	entry, err := c.sm.RetrieveIntegerEntry(proto.NewRecipientFromAddress(c.registry.addr), key)
	require.NoError(c.t, err)
	assert.EqualValues(c.t, expected, entry.Value, key)
}

// TestWorkBoostInVerifier checks the generating balance in a verifier. A script of the block at the last height of
// the first period gets the balance that is used for the first block of the second period.
func TestWorkBoostInVerifier(t *testing.T) {
	for _, tc := range []struct {
		name     string
		features []settings.Feature
		work     uint64 // Of the total 4.
	}{
		{"before Light Node", []settings.Feature{settings.ProvenInference}, 3},
		{"after Light Node", []settings.Feature{settings.ProvenInference, settings.LightNode}, 3},
		{"feature is not active", []settings.Feature{settings.LightNode}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newWBRideChain(t, tc.features...)
			c.advanceTo(wbChainPeriodEnd - 2)
			c.mustApply(c.transfer(c.balance(c.verified)))
			require.Equal(t, wbChainPeriodEnd-1, c.height())

			balance := c.balance(c.verified)
			expected := balance + balance*2*tc.work/4
			err := c.applyTxs(c.transfer(expected + 1))
			require.ErrorContains(t, err, "callAccountScriptWithTx: script failed")
			require.Equal(t, wbChainPeriodEnd-1, c.height())
			c.mustApply(c.transfer(expected))
		})
	}
}

// TestWorkBoostInDApp checks that a transfer and the work recorded earlier in the same invocation change the generating
// balance only if Light Node is active: the balance is lowered first, the boost is applied to the result.
func TestWorkBoostInDApp(t *testing.T) {
	for _, tc := range []struct {
		name     string
		features []settings.Feature
		before   func(balance uint64) uint64
		after    func(balance uint64) uint64
	}{
		{
			name:     "before Light Node",
			features: []settings.Feature{settings.ProvenInference},
			before:   func(b uint64) uint64 { return b + b*2/4 },
			after:    func(b uint64) uint64 { return b + b*2/4 },
		},
		{
			name:     "after Light Node",
			features: []settings.Feature{settings.ProvenInference, settings.LightNode},
			before:   func(b uint64) uint64 { return b + b*2/4 },
			after:    func(b uint64) uint64 { return 2 * (b - wbRideTransfer) },
		},
		{
			name:     "feature is not active",
			features: []settings.Feature{settings.LightNode},
			before:   func(b uint64) uint64 { return b },
			after:    func(b uint64) uint64 { return b - wbRideTransfer },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newWBRideChain(t, tc.features...)
			c.advanceTo(wbChainPeriodEnd - 1)
			balance := c.balance(c.registry)
			c.mustApply(c.invoke())
			require.Equal(t, wbChainPeriodEnd, c.height())
			c.assertRegistryEntry(tc.before(balance), "before")
			c.assertRegistryEntry(tc.after(balance), "after")
			require.Equal(t, balance-wbRideTransfer, c.balance(c.registry))

			// After the invocation the state gives the same balance as the script with Light Node active.
			full, err := c.sm.NewestFullWavesBalance(proto.NewRecipientFromAddress(c.registry.addr))
			require.NoError(t, err)
			gb, err := c.sm.GeneratingBalance(proto.NewRecipientFromAddress(c.registry.addr), wbChainPeriodEnd)
			require.NoError(t, err)
			assert.Equal(t, gb, full.Generating)
			assert.Equal(t, balance-wbRideTransfer, full.Effective)
		})
	}
}
