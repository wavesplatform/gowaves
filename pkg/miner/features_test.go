package miner

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/settings"
	"github.com/wavesplatform/gowaves/pkg/state"
)

func TestParseVoteFeaturesSuccess(t *testing.T) {
	s := "13,14"
	rs, err := ParseVoteFeatures(s)
	require.NoError(t, err)

	require.Equal(t, Features{
		13,
		14,
	}, rs)

	require.Equal(t, []int16{13, 14}, FeaturesToInt16(rs))

	rs, err = ParseVoteFeatures("")
	require.NoError(t, err)
	require.Equal(t, Features{}, rs)

}

func TestParseVoteFeaturesFailure(t *testing.T) {
	s2 := "abc"
	_, err := ParseVoteFeatures(s2)
	require.Error(t, err)
}

func TestFeaturesToInt16SortsAndRemovesDuplicates(t *testing.T) {
	rs, err := ParseVoteFeatures("27,14,13,27,14")
	require.NoError(t, err)
	require.Equal(t, []int16{13, 14, 27}, FeaturesToInt16(rs))
	require.Equal(t, Features{27, 14, 13, 27, 14}, rs, "input must stay untouched")
	require.Empty(t, FeaturesToInt16(nil))
}

// testFeatureState answers as the state does: a derived activation of feature 25 is reported by IsActivated,
// but an approval of feature 27 is not an approval of feature 25.
type testFeatureState struct {
	activated []settings.Feature
	approved  []settings.Feature
}

func (s testFeatureState) IsActivated(id int16) (bool, error) {
	return slices.Contains(s.activated, settings.Feature(id)), nil
}

func (s testFeatureState) IsApproved(id int16) (bool, error) {
	return slices.Contains(s.approved, settings.Feature(id)), nil
}

func TestValidateFeaturesNotImplemented(t *testing.T) {
	_, err := ValidateFeatures(testFeatureState{}, Features{settings.InvokeExpression})
	require.ErrorContains(t, err, "not implemented")
}

func TestValidateFeaturesProvenInference(t *testing.T) {
	rs, err := ValidateFeatures(testFeatureState{}, Features{settings.ProvenInference})
	require.NoError(t, err)
	require.Equal(t, Features{settings.ProvenInference}, rs)
}

// TestValidateFeaturesScheduledProvenInference ports the check of featuresToVote before the activation of feature 27
// from Scala Feature27Spec: feature 25 is still voted for, because its own votes can activate it earlier.
func TestValidateFeaturesScheduledProvenInference(t *testing.T) {
	st := testFeatureState{approved: []settings.Feature{settings.ProvenInference}}
	rs, err := ValidateFeatures(st, Features{settings.DeterministicFinality, settings.ProvenInference})
	require.NoError(t, err)
	require.Equal(t, Features{settings.DeterministicFinality}, rs)
}

// TestValidateFeaturesActiveProvenInference ports the check of featuresToVote after the activation of feature 27
// from Scala Feature27Spec. It uses the real state, which has no record of feature 25.
func TestValidateFeaturesActiveProvenInference(t *testing.T) {
	sets := settings.MustMainNetSettings()
	sets.PreactivatedFeatures = []int16{int16(settings.ProvenInference)}
	st, err := state.NewState(t.Context(), t.TempDir(), true, state.DefaultTestingStateParams(), sets, false, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })

	rs, err := ValidateFeatures(st, Features{settings.DeterministicFinality, settings.ProvenInference})
	require.NoError(t, err)
	require.Empty(t, rs)
}

// TestValidateFeaturesRemoved checks that a vote for the features merged into feature 27 is an error, unlike in Scala,
// and that the default configuration without votes is valid.
func TestValidateFeaturesRemoved(t *testing.T) {
	for _, vote := range []string{"28", "29", "25,28,29"} {
		features, err := ParseVoteFeatures(vote)
		require.NoError(t, err)
		_, err = ValidateFeatures(testFeatureState{}, features)
		require.ErrorContains(t, err, "unknown feature", vote)
	}
	features, err := ParseVoteFeatures("")
	require.NoError(t, err)
	rs, err := ValidateFeatures(testFeatureState{}, features)
	require.NoError(t, err)
	require.Empty(t, rs)
}
