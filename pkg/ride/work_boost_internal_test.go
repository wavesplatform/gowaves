package ride

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/ride/ast"
	ridec "github.com/wavesplatform/gowaves/pkg/ride/compiler"
	"github.com/wavesplatform/gowaves/pkg/types"
)

const (
	boostTestBalance = 10 * proto.PriceConstant
	boostTestPayment = 4 * proto.PriceConstant
	boostTestKey     = "work"
)

// boostCall is a call of BoostNewestGeneratingBalance.
type boostCall struct {
	account proto.AddressID
	balance uint64
	entry   proto.DataEntry // The entry of the dApp changed by the script, nil if there is no such entry.
	overlay bool            // The access to the changed entries was given.
}

// withBoost makes the state multiply generating balances by the integer entry of the account that the script changed.
// The multiplier is 3 without the entry and 1 if the entry is not an integer.
func (e *testEnv) withBoost(calls *[]boostCall) *testEnv {
	e.boost = func(id proto.AddressID, balance uint64, changed types.ChangedDataEntryGetter) (uint64, error) {
		call := boostCall{account: id, balance: balance, overlay: changed != nil}
		multiplier := uint64(3)
		if changed != nil {
			if entry, ok := changed(e.dAppAddr, boostTestKey); ok {
				call.entry = entry
				multiplier = 1
				if ie, isInt := entry.(*proto.IntegerDataEntry); isInt {
					multiplier = uint64(ie.Value) // #nosec G115: positive in tests.
				}
			}
		}
		*calls = append(*calls, call)
		return balance * multiplier, nil
	}
	return e
}

func newBoostTestEnv(t *testing.T, src string, lightNode bool, calls *[]boostCall) (*testEnv, *ast.Tree) {
	tree, errs := ridec.CompileToTree(src)
	require.NoError(t, errors.Join(errs...))
	sender := newTestAccount(t, "SENDER")
	dApp := newTestAccount(t, "DAPP1")
	env := newTestEnv(t).withLibVersion(ast.LibV5).withComplexityLimit(26000).
		withBlockV5Activated().withProtobufTx().withRideV6Activated().
		withDataEntriesSizeV2().withMessageLengthV3().withValidateInternalPayments().
		withThis(dApp).withDApp(dApp).withSender(sender).
		withInvocation("call", withTransactionID(crypto.Digest{})).withTree(dApp, tree).
		withWavesBalance(sender, 0).
		withWavesBalance(dApp, boostTestBalance, 0, 0, boostTestBalance).
		withBoost(calls)
	if lightNode {
		env = env.withLightNodeActivated()
	}
	return env.withWrappedState(), tree
}

// TestBoostOfGeneratingBalanceInDApp checks that a payment and an entry made earlier in the same invocation change
// the boosted generating balance only if Light Node is active.
func TestBoostOfGeneratingBalanceInDApp(t *testing.T) {
	const src = `
		{-# STDLIB_VERSION 5 #-}
		{-# CONTENT_TYPE DAPP #-}
		{-# SCRIPT_TYPE ACCOUNT #-}

		@Callable(i)
		func call(kind: String) = {
		  strict before = wavesBalance(this)
		  strict r = invoke(this, "change", [kind], [])
		  strict after = wavesBalance(this)
		  ([], [before.generating, after.generating, after.effective, after.available, after.regular])
		}

		@Callable(i)
		func change(kind: String) = {
		  let entry = match kind {
		    case "integer" => [IntegerEntry("work", 2)]
		    case "string" => [StringEntry("work", "2")]
		    case "delete" => [DeleteEntry("work")]
		    case "other" => [IntegerEntry("other", 2)]
		    case _ => []
		  }
		  (entry :+ ScriptTransfer(i.originCaller, 400000000, unit), unit)
		}`
	const reduced = boostTestBalance - boostTestPayment
	for _, tc := range []struct {
		kind       string
		lightNode  bool
		generating int64
		entry      proto.DataEntry
	}{
		{"none", false, boostTestBalance * 3, nil},
		{"integer", false, boostTestBalance * 3, nil},
		{"delete", false, boostTestBalance * 3, nil},
		{"none", true, reduced * 3, nil},
		{"other", true, reduced * 3, nil},
		{"integer", true, reduced * 2, &proto.IntegerDataEntry{Key: boostTestKey, Value: 2}},
		{"string", true, reduced, &proto.StringDataEntry{Key: boostTestKey, Value: "2"}},
		{"delete", true, reduced, &proto.DeleteDataEntry{Key: boostTestKey}},
	} {
		name := tc.kind + "/before Light Node"
		if tc.lightNode {
			name = tc.kind + "/after Light Node"
		}
		t.Run(name, func(t *testing.T) {
			var calls []boostCall
			env, tree := newBoostTestEnv(t, src, tc.lightNode, &calls)
			res, err := CallFunction(env.toEnv(), tree,
				proto.NewFunctionCall("call", proto.Arguments{proto.NewStringArgument(tc.kind)}))
			require.NoError(t, err)
			assert.Equal(t, rideList{
				rideInt(boostTestBalance * 3), rideInt(tc.generating), rideInt(reduced), rideInt(reduced), rideInt(reduced),
			}, res.userResult())

			balance := uint64(boostTestBalance)
			if tc.lightNode {
				balance = reduced
			}
			dApp := env.dAppAddr.ID()
			// Only the calls of wavesBalance boost the balance, the checks of payments and transfers don't.
			assert.Equal(t, []boostCall{
				{account: dApp, balance: boostTestBalance, overlay: tc.lightNode},
				{account: dApp, balance: balance, entry: tc.entry, overlay: tc.lightNode},
			}, calls)
		})
	}
}

func TestBoostErrorOfGeneratingBalance(t *testing.T) {
	const src = `
		{-# STDLIB_VERSION 5 #-}
		{-# CONTENT_TYPE DAPP #-}
		{-# SCRIPT_TYPE ACCOUNT #-}

		@Callable(i)
		func call() = ([], wavesBalance(this).generating)`
	env, tree := newBoostTestEnv(t, src, true, nil)
	env.boost = func(proto.AddressID, uint64, types.ChangedDataEntryGetter) (uint64, error) {
		return 0, errors.New("boost failure")
	}
	_, err := CallFunction(env.toEnv(), tree, proto.NewFunctionCall("call", proto.Arguments{}))
	require.ErrorContains(t, err, "boost failure")
}

// TestLeaseActionChecksAvailableBalance checks that a lease made by an internal invocation is limited by the available
// balance, i.e. without the money that is already leased, and that the check doesn't boost the generating balance.
func TestLeaseActionChecksAvailableBalance(t *testing.T) {
	const (
		src = `
		{-# STDLIB_VERSION 5 #-}
		{-# CONTENT_TYPE DAPP #-}
		{-# SCRIPT_TYPE ACCOUNT #-}

		@Callable(i)
		func call(amount: Int) = {
		  strict r = invoke(this, "lease", [amount], [])
		  ([], unit)
		}

		@Callable(i)
		func lease(amount: Int) = ([Lease(i.originCaller, amount)], unit)`
		leased    = 4 * proto.PriceConstant
		available = boostTestBalance - leased
	)
	for _, tc := range []struct {
		name   string
		amount int64
		fail   bool
	}{
		{"all available balance", available, false},
		{"more than available balance", available + 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []boostCall
			env, tree := newBoostTestEnv(t, src, true, &calls)
			env.withWavesBalance(env.dApp, boostTestBalance, 0, leased, boostTestBalance)
			_, err := CallFunction(env.toEnv(), tree,
				proto.NewFunctionCall("call", proto.Arguments{proto.NewIntegerArgument(tc.amount)}))
			if tc.fail {
				require.ErrorContains(t, err, "not enough money on the available balance of the account")
			} else {
				require.NoError(t, err)
			}
			assert.Empty(t, calls)
		})
	}
}
