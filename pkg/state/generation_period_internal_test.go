package state

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

const generationPeriodTestLength = 8

func newGenerationPeriodTestState(t *testing.T) (*stateManager, *testStorageObjects) {
	bs := settings.MustMainNetSettings()
	bs.GenerationPeriod = generationPeriodTestLength
	return createMockStateManager(t, bs)
}

func TestNewestGenerationPeriodOf(t *testing.T) {
	const activationHeight = 10
	state, stor := newGenerationPeriodTestState(t)
	stor.addBlock(t, blockID0)
	err := stor.entities.features.activateFeature(int16(settings.DeterministicFinality),
		&activatedFeaturesRecord{activationHeight}, blockID0)
	require.NoError(t, err)
	stor.flush(t)

	type period struct{ start, end proto.Height }
	for _, test := range []struct {
		name   string
		height proto.Height
		ok     bool
		period period
	}{
		{"zero height", 0, false, period{}},
		{"below activation", activationHeight - 1, false, period{}},
		{"activation height", activationHeight, true, period{10, 18}},
		{"inside of the first period", 14, true, period{10, 18}},
		{"end of the first period", 18, true, period{10, 18}},
		{"start of the second period", 19, true, period{19, 26}},
		{"end of the second period", 26, true, period{19, 26}},
		{"start of the third period", 27, true, period{27, 34}},
		{"end of the third period", 34, true, period{27, 34}},
		{"future height", 1000, true, period{995, 1002}},
		// The end of the period exceeds the maximal Int of Scala, the Ride function wraps it as Scala does.
		{"max int32", math.MaxInt32, true, period{2147483643, 2147483650}},
	} {
		t.Run(test.name, func(t *testing.T) {
			start, end, ok, pErr := state.NewestGenerationPeriodOf(test.height)
			require.NoError(t, pErr)
			assert.Equal(t, test.ok, ok)
			assert.Equal(t, test.period, period{start, end})
		})
	}
}

func TestNewestGenerationPeriodOfWithoutDeterministicFinality(t *testing.T) {
	state, stor := newGenerationPeriodTestState(t)
	stor.addBlock(t, blockID0)
	stor.flush(t)
	for _, h := range []proto.Height{0, 1, 2, 1000, math.MaxInt32} {
		start, end, ok, err := state.NewestGenerationPeriodOf(h)
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Zero(t, start)
		assert.Zero(t, end)
	}
}

func TestNewestGenerationPeriodOfApprovedDeterministicFinality(t *testing.T) {
	state, stor := newGenerationPeriodTestState(t)
	approvalHeight := stor.settings.ActivationWindowSize(1)
	futureActivationHeight := approvalHeight + stor.settings.ActivationWindowSize(approvalHeight)
	stor.addBlock(t, blockID0)
	err := stor.entities.features.approveFeature(int16(settings.DeterministicFinality),
		&approvedFeaturesRecord{approvalHeight}, blockID0)
	require.NoError(t, err)
	stor.flush(t)

	for _, h := range []proto.Height{approvalHeight, futureActivationHeight - 1} {
		_, _, ok, pErr := state.NewestGenerationPeriodOf(h)
		require.NoError(t, pErr)
		assert.False(t, ok, "height %d", h)
	}
	start, end, ok, err := state.NewestGenerationPeriodOf(futureActivationHeight)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, futureActivationHeight, start)
	assert.Equal(t, futureActivationHeight+generationPeriodTestLength, end)

	start, end, ok, err = state.NewestGenerationPeriodOf(futureActivationHeight + generationPeriodTestLength + 1)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, futureActivationHeight+generationPeriodTestLength+1, start)
	assert.Equal(t, futureActivationHeight+2*generationPeriodTestLength, end)
}
