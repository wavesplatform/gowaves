package ride

import (
	stderrs "errors"
	"fmt"
	"math"
	"reflect"
	"testing"

	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/ride/ast"
	ridec "github.com/wavesplatform/gowaves/pkg/ride/compiler"
)

func TestGenerationPeriod(t *testing.T) {
	for _, test := range []struct {
		name       string
		height     rideInt
		stateCall  bool
		start, end proto.Height
		ok         bool
		r          rideType
	}{
		{"first period", 10, true, 10, 18, true, tuple2{el1: rideInt(10), el2: rideInt(18)}},
		{"later period", 27, true, 27, 34, true, tuple2{el1: rideInt(27), el2: rideInt(34)}},
		{"zero height", 0, true, 0, 0, false, rideUnit{}},
		{"below activation", 9, true, 0, 0, false, rideUnit{}},
		// The end of the period does not fit into Int, Scala returns the wrapped around value.
		{"max int32", math.MaxInt32, true, 2147483643, 2147483650, true,
			tuple2{el1: rideInt(2147483643), el2: rideInt(-2147483646)}},
		{"minus one", -1, false, 0, 0, false, rideUnit{}},
		{"min int64", math.MinInt64, false, 0, 0, false, rideUnit{}},
		{"max int32 plus one", math.MaxInt32 + 1, false, 0, 0, false, rideUnit{}},
		{"max int64", math.MaxInt64, false, 0, 0, false, rideUnit{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			te := newTestEnv(t).withLibVersion(ast.LibV10)
			if test.stateCall {
				te.ms.EXPECT().NewestGenerationPeriodOf(proto.Height(test.height)).
					Return(test.start, test.end, test.ok, nil).Once()
			}
			r, err := generationPeriod(te.toEnv(), test.height)
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		})
	}
}

func TestGenerationPeriodErrors(t *testing.T) {
	te := newTestEnv(t).withLibVersion(ast.LibV10)
	_, err := generationPeriod(te.toEnv())
	assert.Error(t, err)
	_, err = generationPeriod(te.toEnv(), rideInt(1), rideInt(2))
	assert.Error(t, err)
	_, err = generationPeriod(te.toEnv(), rideString("1"))
	assert.Error(t, err)
	_, err = generationPeriod(te.toEnv(), nil)
	assert.Error(t, err)

	te.ms.EXPECT().NewestGenerationPeriodOf(proto.Height(5)).Return(0, 0, false, errors.New("state failure")).Once()
	_, err = generationPeriod(te.toEnv(), rideInt(5))
	assert.ErrorContains(t, err, "state failure")
}

func TestGenerationPeriodEvaluation(t *testing.T) {
	const src = `
{-# STDLIB_VERSION 10 #-}
{-# CONTENT_TYPE DAPP #-}
{-# SCRIPT_TYPE ACCOUNT #-}
@Callable(i)
func probe(h: Int) = {
  let period = generationPeriod(h)
  if (isDefined(period)) then {
    let (start, end) = period.value()
    [BooleanEntry("defined", true), IntegerEntry("start", start), IntegerEntry("end", end)]
  } else [BooleanEntry("defined", false), DeleteEntry("start"), DeleteEntry("end")]
}`
	tree, errs := ridec.CompileToTree(src)
	require.Empty(t, errs)
	dApp := newTestAccount(t, "DAPP")
	sender := newTestAccount(t, "SENDER")
	for _, test := range []struct {
		name    string
		height  int64
		call    bool
		start   proto.Height
		end     proto.Height
		ok      bool
		entries []proto.DataEntry
	}{
		{"defined", 19, true, 19, 26, true, []proto.DataEntry{
			&proto.BooleanDataEntry{Key: "defined", Value: true},
			&proto.IntegerDataEntry{Key: "start", Value: 19},
			&proto.IntegerDataEntry{Key: "end", Value: 26},
		}},
		{"wrapped end", math.MaxInt32, true, 2147483643, 2147483650, true, []proto.DataEntry{
			&proto.BooleanDataEntry{Key: "defined", Value: true},
			&proto.IntegerDataEntry{Key: "start", Value: 2147483643},
			&proto.IntegerDataEntry{Key: "end", Value: -2147483646},
		}},
		{"undefined", 2, true, 0, 0, false, []proto.DataEntry{
			&proto.BooleanDataEntry{Key: "defined", Value: false},
			&proto.DeleteDataEntry{Key: "start"},
			&proto.DeleteDataEntry{Key: "end"},
		}},
		{"beyond Int", math.MaxInt64, false, 0, 0, false, []proto.DataEntry{
			&proto.BooleanDataEntry{Key: "defined", Value: false},
			&proto.DeleteDataEntry{Key: "start"},
			&proto.DeleteDataEntry{Key: "end"},
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			env := newTestEnv(t).withLibVersion(ast.LibV10).withComplexityLimit(52000).
				withBlockV5Activated().withProtobufTx().withRideV6Activated().
				withDataEntriesSizeV2().withMessageLengthV3().withValidateInternalPayments().
				withThis(dApp).withDApp(dApp).withSender(sender).
				withInvocation("probe", withTransactionID(crypto.Digest{})).withTree(dApp, tree).
				withWrappedState()
			if test.call {
				env.ms.EXPECT().NewestGenerationPeriodOf(proto.Height(test.height)).
					Return(test.start, test.end, test.ok, nil).Once()
			}
			res, err := CallFunction(env.toEnv(), tree,
				proto.NewFunctionCall("probe", proto.Arguments{proto.NewIntegerArgument(test.height)}))
			require.NoError(t, err)
			r, ok := res.(DAppResult)
			require.True(t, ok)
			entries := make([]proto.DataEntry, 0, len(r.actions))
			for _, a := range r.actions {
				da, isData := a.(*proto.DataEntryScriptAction)
				require.True(t, isData)
				entries = append(entries, da.Entry)
			}
			assert.Equal(t, test.entries, entries)
		})
	}
}

func TestIsCommittedGenerator(t *testing.T) {
	addr, err := proto.NewAddressFromString("3P3p1SmQq78f1wf8mzUBr5BYWfxcwQJ4Fcz")
	require.NoError(t, err)
	brokenChecksum := addr.Bytes()
	brokenChecksum[len(brokenChecksum)-1] ^= 0xff
	var brokenAddr proto.WavesAddress
	copy(brokenAddr[:], brokenChecksum)
	for _, test := range []struct {
		name      string
		generator rideType
		height    rideInt
		stateCall bool
		stateAddr proto.WavesAddress
		committed bool
	}{
		{"committed address", rideAddress(addr), 12, true, addr, true},
		{"not committed address", rideAddress(addr), 21, true, addr, false},
		{"committed address like", rideAddressLike(addr.Bytes()), 12, true, addr, true},
		{"address like with broken checksum", rideAddressLike(brokenChecksum), 12, true, brokenAddr, false},
		{"zero height", rideAddress(addr), 0, true, addr, false},
		{"max int32", rideAddress(addr), math.MaxInt32, true, addr, false},
		{"short address like", rideAddressLike(addr.Bytes()[:proto.WavesAddressSize-1]), 12, false, addr, false},
		{"long address like", rideAddressLike(append(addr.Bytes(), 0)), 12, false, addr, false},
		{"empty address like", rideAddressLike(nil), 12, false, addr, false},
		{"minus one", rideAddress(addr), -1, false, addr, false},
		{"min int64", rideAddress(addr), math.MinInt64, false, addr, false},
		{"max int32 plus one", rideAddress(addr), math.MaxInt32 + 1, false, addr, false},
		{"max int64", rideAddress(addr), math.MaxInt64, false, addr, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			te := newTestEnv(t).withLibVersion(ast.LibV10)
			if test.stateCall {
				te.ms.EXPECT().NewestIsCommittedGenerator(test.stateAddr, proto.Height(test.height)).
					Return(test.committed, nil).Once()
			}
			r, rErr := isCommittedGenerator(te.toEnv(), test.generator, test.height)
			require.NoError(t, rErr)
			assert.Equal(t, rideBoolean(test.committed), r)
		})
	}
}

func TestIsCommittedGeneratorErrors(t *testing.T) {
	addr := rideAddress(proto.WavesAddress{})
	te := newTestEnv(t).withLibVersion(ast.LibV10)
	for _, args := range [][]rideType{
		nil,
		{addr},
		{addr, rideInt(1), rideInt(2)},
		{rideString("3P3p1SmQq78f1wf8mzUBr5BYWfxcwQJ4Fcz"), rideInt(1)},
		{rideAlias(proto.Alias{}), rideInt(1)},
		{addr, rideString("1")},
		{nil, rideInt(1)},
		{addr, nil},
	} {
		_, err := isCommittedGenerator(te.toEnv(), args...)
		assert.Error(t, err, "arguments %v", args)
	}

	te.ms.EXPECT().NewestIsCommittedGenerator(proto.WavesAddress{}, proto.Height(5)).
		Return(false, errors.New("state failure")).Once()
	_, err := isCommittedGenerator(te.toEnv(), addr, rideInt(5))
	assert.ErrorContains(t, err, "state failure")
}

// TestIsCommittedGeneratorEvaluation evaluates the probe of Scala GenerationPeriodFunctionsTest through the wrapped
// state, with the generator given by addressFromStringValue and by the Address constructor.
func TestIsCommittedGeneratorEvaluation(t *testing.T) {
	const src = `
{-# STDLIB_VERSION 10 #-}
{-# CONTENT_TYPE DAPP #-}
{-# SCRIPT_TYPE ACCOUNT #-}
@Callable(i)
func probe(generator: String, at: Int) = [
  BooleanEntry("committed", isCommittedGenerator(addressFromStringValue(generator), at)),
  BooleanEntry("constructed", isCommittedGenerator(Address(fromBase58String(generator)), at))
]`
	tree, errs := ridec.CompileToTree(src)
	require.Empty(t, errs)
	dApp := newTestAccount(t, "DAPP")
	sender := newTestAccount(t, "SENDER")
	generator := newTestAccount(t, "GENERATOR")
	for _, test := range []struct {
		name      string
		at        int64
		call      bool
		committed bool
	}{
		{"committed", 12, true, true},
		{"not committed", 22, true, false},
		{"minus one", -1, false, false},
		{"max int64", math.MaxInt64, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			env := newTestEnv(t).withLibVersion(ast.LibV10).withComplexityLimit(52000).
				withBlockV5Activated().withProtobufTx().withRideV6Activated().
				withDataEntriesSizeV2().withMessageLengthV3().withValidateInternalPayments().
				withThis(dApp).withDApp(dApp).withSender(sender).
				withInvocation("probe", withTransactionID(crypto.Digest{})).withTree(dApp, tree).
				withWrappedState()
			if test.call {
				env.ms.EXPECT().NewestIsCommittedGenerator(generator.address(), proto.Height(test.at)).
					Return(test.committed, nil).Twice()
			}
			res, err := CallFunction(env.toEnv(), tree, proto.NewFunctionCall("probe", proto.Arguments{
				proto.NewStringArgument(generator.address().String()), proto.NewIntegerArgument(test.at),
			}))
			require.NoError(t, err)
			r, ok := res.(DAppResult)
			require.True(t, ok)
			entries := make([]proto.DataEntry, 0, len(r.actions))
			for _, a := range r.actions {
				da, isData := a.(*proto.DataEntryScriptAction)
				require.True(t, isData)
				entries = append(entries, da.Entry)
			}
			assert.Equal(t, []proto.DataEntry{
				&proto.BooleanDataEntry{Key: "committed", Value: test.committed},
				&proto.BooleanDataEntry{Key: "constructed", Value: test.committed},
			}, entries)
		})
	}
}

type generationPeriodFunctionTestCase struct {
	name       string
	id         string
	fn         rideFunction
	complexity int
	call       string
	// estimations of the call by the estimators V1 to V4.
	estimations [4]int
}

func generationPeriodFunctionsTestCases() []generationPeriodFunctionTestCase {
	return []generationPeriodFunctionTestCase{
		// The overheads: isDefined costs 1, a constant costs 1 for the estimators V1 to V3,
		// a reference costs 2 for the estimators V1 and V2 and 1 for V3.
		{"generationPeriod", "1010", generationPeriod, 5, "isDefined(generationPeriod(1))",
			[4]int{5 + 2, 5 + 2, 5 + 2, 5 + 1}},
		{"isCommittedGenerator", "1011", isCommittedGenerator, 10, "isCommittedGenerator(this, 1)",
			[4]int{10 + 3, 10 + 3, 10 + 2, 10}},
	}
}

func TestGenerationPeriodFunctionsRegisteredOnlyInV10(t *testing.T) {
	check9, err := selectFunctionChecker(ast.LibV9)
	require.NoError(t, err)
	check10, err := selectFunctionChecker(ast.LibV10)
	require.NoError(t, err)
	byID10, err := selectFunctions(ast.LibV10)
	require.NoError(t, err)
	names10, err := selectFunctionNameProvider(ast.LibV10)
	require.NoError(t, err)
	for _, tc := range generationPeriodFunctionsTestCases() {
		t.Run(tc.name, func(t *testing.T) {
			_, ok := check9(tc.id)
			assert.False(t, ok, "function %s must be unknown in V9", tc.id)
			_, ok = CatalogueV9[tc.id]
			assert.False(t, ok)

			idx, ok := check10(tc.id)
			require.True(t, ok, "function %s must be known in V10", tc.id)
			assert.Equal(t, tc.id, names10(int(idx)))
			assert.Equal(t, reflect.ValueOf(tc.fn).Pointer(), reflect.ValueOf(byID10(int(idx))).Pointer())
			assert.Equal(t, tc.complexity, CatalogueV10[tc.id])
			assert.Equal(t, tc.complexity, EvaluationCatalogueV10EvaluatorV1[tc.id])
			assert.Equal(t, tc.complexity, EvaluationCatalogueV10EvaluatorV2[tc.id])
		})
	}
}

// TestGenerationPeriodFunctionsCompilation ports "Ride V9 has neither function" of Scala
// GenerationPeriodFunctionsTest and checks the estimation of both functions.
func TestGenerationPeriodFunctionsCompilation(t *testing.T) {
	const tmpl = `
{-# STDLIB_VERSION %d #-}
{-# CONTENT_TYPE EXPRESSION #-}
{-# SCRIPT_TYPE ACCOUNT #-}
%s`
	for _, tc := range generationPeriodFunctionsTestCases() {
		t.Run(tc.name, func(t *testing.T) {
			_, errs := ridec.CompileToTree(fmt.Sprintf(tmpl, ast.LibV9, tc.call))
			require.NotEmpty(t, errs, "%s must not compile in V9", tc.name)
			assert.ErrorContains(t, errs[0], "Undefined function '"+tc.name)

			tree, errs := ridec.CompileToTree(fmt.Sprintf(tmpl, ast.LibV10, tc.call))
			require.NoError(t, stderrs.Join(errs...))
			for i, expected := range tc.estimations {
				v := i + 1
				e, err := EstimateTree(tree, v)
				require.NoError(t, err, "estimator V%d", v)
				assert.Equal(t, expected, e.Estimation, "estimator V%d", v)
			}
		})
	}
}
