package settings

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFeatureIDs(t *testing.T) {
	// Numbering follows the Scala node (version-1.7.x with PR #4184).
	assert.Equal(t, Feature(25), DeterministicFinality)
	assert.Equal(t, Feature(26), AdjustedBlockRewardDistribution)
	assert.Equal(t, Feature(27), ProvenInference)
	assert.Equal(t, Feature(30), leaseExpiration)
	assert.Equal(t, Feature(31), continuationTransaction)
	assert.Equal(t, Feature(32), InvokeExpression)
}

func TestNotImplementedFeaturesInfo(t *testing.T) {
	for _, tc := range []struct {
		f    Feature
		desc string
	}{
		{30, "Lease Expiration"},
		{31, "Continuation Transaction"},
		{32, "InvokeExpression"},
	} {
		info, ok := FeaturesInfo[tc.f]
		assert.True(t, ok, "feature %d is not registered", tc.f)
		assert.False(t, info.Implemented, "feature %d must not be implemented yet", tc.f)
		assert.Equal(t, tc.desc, info.Description)
	}
}

// TestCombinedFeature27 mirrors Scala Feature27Spec "only feature 27 is available for voting on the combined changes".
func TestCombinedFeature27(t *testing.T) {
	info, ok := FeaturesInfo[27]
	assert.True(t, ok, "feature 27 is not registered")
	assert.True(t, info.Implemented)
	assert.Equal(t, "RIDE V10, Proven Inference and Finality Improvements", info.Description)
	assert.NotContains(t, FeaturesInfo, Feature(28))
	assert.NotContains(t, FeaturesInfo, Feature(29))
}

func TestLastFeature(t *testing.T) {
	assert.Equal(t, ProvenInference, LastFeature())
}
