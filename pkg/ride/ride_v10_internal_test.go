package ride

import (
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/ride/ast"
	"github.com/wavesplatform/gowaves/pkg/util/byte_helpers"
)

// rideV10NewFunctions lists the functions that Ride V10 adds on top of V9, with their complexities.
// Everything else in V10 must be exactly as in V9.
func rideV10NewFunctions() map[string]int {
	return map[string]int{
		"904":  250,  // mlDsa44Verify
		"905":  350,  // mlDsa65Verify
		"906":  450,  // mlDsa87Verify
		"907":  1000, // tdxQuoteCollateralKeys
		"908":  3000, // verifyTdxQuote
		"909":  500,  // ed25519Verify
		"910":  500,  // parseDstackMrConfig
		"911":  500,  // validateX509Crl
		"912":  100,  // dcapIssuerRole
		"913":  500,  // parseDcapCollateralMetadata
		"914":  43,   // validateCertificateChainOffline
		"1010": 5,    // generationPeriod
		"1011": 10,   // isCommittedGenerator
	}
}

func TestRideV10IsMaxLibraryVersion(t *testing.T) {
	assert.Equal(t, ast.LibV10, ast.CurrentMaxLibraryVersion())
	lv, err := ast.NewLibraryVersion(10)
	require.NoError(t, err)
	assert.Equal(t, ast.LibV10, lv)
	_, err = ast.NewLibraryVersion(11)
	assert.EqualError(t, err, "unsupported library version '11'")
}

func TestRideV10Selectors(t *testing.T) {
	const unsupported = ast.LibV10 + 1
	for _, test := range []struct {
		name     string
		selector func(ast.LibraryVersion) (any, error)
	}{
		{"selectFunctionsByName", func(v ast.LibraryVersion) (any, error) { return selectFunctionsByName(v, true) }},
		{"selectFunctionsByName (expression)", func(v ast.LibraryVersion) (any, error) {
			return selectFunctionsByName(v, false)
		}},
		{"selectFunctions", func(v ast.LibraryVersion) (any, error) { return selectFunctions(v) }},
		{"selectFunctionChecker", func(v ast.LibraryVersion) (any, error) { return selectFunctionChecker(v) }},
		{"selectEvaluationCostsProvider V1", func(v ast.LibraryVersion) (any, error) {
			return selectEvaluationCostsProvider(v, evaluatorV1)
		}},
		{"selectEvaluationCostsProvider V2", func(v ast.LibraryVersion) (any, error) {
			return selectEvaluationCostsProvider(v, evaluatorV2)
		}},
		{"selectFunctionNameProvider", func(v ast.LibraryVersion) (any, error) { return selectFunctionNameProvider(v) }},
		{"selectConstants", func(v ast.LibraryVersion) (any, error) { return selectConstants(v) }},
		{"selectConstantsChecker", func(v ast.LibraryVersion) (any, error) { return selectConstantsChecker(v) }},
		{"selectConstantNames", func(v ast.LibraryVersion) (any, error) { return selectConstantNames(v) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			r, err := test.selector(ast.LibV10)
			require.NoError(t, err)
			assert.NotNil(t, r)
			_, err = test.selector(unsupported)
			assert.EqualError(t, err, "unsupported library version '11'")
		})
	}
}

func TestRideV10FunctionsExtendV9(t *testing.T) {
	for name, f9 := range _functions_map_V9 {
		f10, ok := _functions_map_V10[name]
		if assert.True(t, ok, "function %q of V9 is missing in V10", name) {
			assert.Equal(t, reflect.ValueOf(f9).Pointer(), reflect.ValueOf(f10).Pointer(),
				"function %q differs between V9 and V10", name)
		}
	}
	var added []string
	for name := range _functions_map_V10 {
		if _, ok := _functions_map_V9[name]; !ok {
			added = append(added, name)
		}
	}
	slices.Sort(added)
	assert.Equal(t, slices.Sorted(maps.Keys(rideV10NewFunctions())), nilIfEmpty(added))
}

func TestRideV10CataloguesExtendV9(t *testing.T) {
	for _, test := range []struct {
		name    string
		v9, v10 map[string]int
	}{
		{"Catalogue", CatalogueV9, CatalogueV10},
		{"EvaluationCatalogue EvaluatorV1", EvaluationCatalogueV9EvaluatorV1, EvaluationCatalogueV10EvaluatorV1},
		{"EvaluationCatalogue EvaluatorV2", EvaluationCatalogueV9EvaluatorV2, EvaluationCatalogueV10EvaluatorV2},
	} {
		t.Run(test.name, func(t *testing.T) {
			expected := maps.Clone(test.v9)
			maps.Copy(expected, rideV10NewFunctions())
			assert.Equal(t, expected, test.v10)
		})
	}
}

func TestRideV10ConstantsEqualV9(t *testing.T) {
	assert.Equal(t, ConstantsV9, ConstantsV10)
	for i := range ConstantsV9 {
		assert.Equal(t, reflect.ValueOf(constantV9(i)).Pointer(), reflect.ValueOf(constantV10(i)).Pointer(),
			"constant %q differs between V9 and V10", ConstantsV9[i])
	}
}

func TestRideV10ConstraintsEqualV9(t *testing.T) {
	c9, err := MaxChainInvokeComplexityByVersion(ast.LibV9)
	require.NoError(t, err)
	c10, err := MaxChainInvokeComplexityByVersion(ast.LibV10)
	require.NoError(t, err)
	assert.Equal(t, c9, c10)
	assert.Equal(t, MaxAssetVerifierComplexity(ast.LibV9), MaxAssetVerifierComplexity(ast.LibV10))
}

func nilIfEmpty(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}

// TestRideV10ObjectsEqualV9 checks that the converters building transaction, invocation and block info objects
// give the same result for V10 as for V9, so V10 dApps, callables and asset scripts see the same objects.
func TestRideV10ObjectsEqualV9(t *testing.T) {
	f := newConvBenchFixture(t)
	invoke := byte_helpers.InvokeScriptWithProofs.Transaction
	expression := convBenchInvokeExpression(t, f)
	ethInvoke := convBenchEthereum(t, f)[2]
	payments := f.native.accounts.payments()
	blockInfo := *f.native.state.blockInfo
	blockInfo.Rewards = proto.Rewards{
		proto.NewReward(f.native.accounts.sender, 600_000_000),
		proto.NewReward(f.native.accounts.dApp, 200_000_000),
	}
	check := func(t *testing.T, fn func(v ast.LibraryVersion) (rideType, error)) {
		o9, err := fn(ast.LibV9)
		require.NoError(t, err)
		o10, err := fn(ast.LibV10)
		require.NoError(t, err)
		assert.Equal(t, o9, o10)
	}
	for _, c := range convBenchTxCases(t, f) {
		t.Run("transactionToObject/"+c.name(), func(t *testing.T) {
			check(t, func(v ast.LibraryVersion) (rideType, error) { return transactionToObject(f.envs[v], c.tx) })
		})
	}
	t.Run("invocationToObject/InvokeScriptWithProofs", func(t *testing.T) {
		check(t, func(v ast.LibraryVersion) (rideType, error) { return invocationToObject(v, nativeBenchScheme, invoke) })
	})
	t.Run("invocationToObject/InvokeExpression", func(t *testing.T) {
		check(t, func(v ast.LibraryVersion) (rideType, error) {
			return invocationToObject(v, nativeBenchScheme, expression)
		})
	})
	t.Run("ethereumInvocationToObject", func(t *testing.T) {
		check(t, func(v ast.LibraryVersion) (rideType, error) {
			return ethereumInvocationToObject(v, nativeBenchScheme, ethInvoke, payments)
		})
	})
	t.Run("blockInfoToObject", func(t *testing.T) {
		check(t, func(v ast.LibraryVersion) (rideType, error) { return blockInfoToObject(&blockInfo, v) })
	})
}
