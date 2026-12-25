package ride

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/ride/ast"
	ridec "github.com/wavesplatform/gowaves/pkg/ride/compiler"
	"github.com/wavesplatform/gowaves/pkg/ride/serialization"
)

// TestHearthRegistryContract compiles the Hearth collateral registry of Waves PR #4165 as an acceptance test of
// the Ride V10 compiler, serialization and estimator V4. The contract is copied unmodified from
// node/tests/src/test/resources/hearth/collateral.ride at commit 4b72d08fbc (branch docs/hearth-chain-contract).
func TestHearthRegistryContract(t *testing.T) {
	const (
		maxCallableComplexity = 52000 // DApp callables V6 to V10, see transactionChecker.checkScriptComplexity.
		maxVerifierComplexity = 2000  // Reduced verifier complexity after BlockV5.
	)
	src, err := os.ReadFile(filepath.Join("testData", "hearth", "collateral.ride"))
	require.NoError(t, err)
	script, errs := ridec.Compile(string(src), false, false)
	require.NoError(t, errors.Join(errs...))
	assert.LessOrEqual(t, len(script), proto.MaxContractScriptSizeV6)
	assert.LessOrEqual(t, len(script), proto.MaxContractScriptSizeV1V5)

	tree, err := serialization.Parse(script)
	require.NoError(t, err)
	assert.Equal(t, ast.LibV10, tree.LibVersion)
	assert.True(t, tree.IsDApp())
	assert.True(t, tree.HasVerifier())
	reserialized, err := serialization.SerializeTree(tree)
	require.NoError(t, err)
	assert.Equal(t, script, reserialized)

	callables := []string{
		"setup", "updateBoostPolicy", "registerRootCrl", "registerIssuer", "registerPckCrl", "copyCollateralHead",
		"registerSignedCollateral", "startBoost", "reserve", "requestWithdrawal", "claimWithdrawal", "settle",
		"stake", "requestUnstake", "claimUnstaked", "claimCred",
	}
	estimation, err := EstimateTree(tree, 4)
	require.NoError(t, err)
	require.Len(t, estimation.Functions, len(callables))
	maxComplexity := 0
	for _, name := range callables {
		c, ok := estimation.Functions[name]
		require.True(t, ok, "callable %q is not estimated", name)
		assert.Positive(t, c, name)
		assert.LessOrEqual(t, c, maxCallableComplexity, name)
		maxComplexity = max(maxComplexity, c)
	}
	assert.Equal(t, maxComplexity, estimation.Estimation)
	assert.Positive(t, estimation.Verifier)
	assert.LessOrEqual(t, estimation.Verifier, maxVerifierComplexity)

	// Regression values of the Gowaves estimator V4. They are not compared with the Scala estimator yet.
	assert.Equal(t, TreeEstimation{
		Estimation: 6559,
		Verifier:   185,
		Functions: map[string]int{
			"claimCred": 149, "claimUnstaked": 90, "claimWithdrawal": 176, "copyCollateralHead": 10,
			"registerIssuer": 440, "registerPckCrl": 1178, "registerRootCrl": 845, "registerSignedCollateral": 1067,
			"requestUnstake": 267, "requestWithdrawal": 151, "reserve": 240, "settle": 3947, "setup": 685,
			"stake": 267, "startBoost": 6559, "updateBoostPolicy": 613,
		},
	}, estimation)
}
