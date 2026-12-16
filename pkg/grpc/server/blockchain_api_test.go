package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/emptypb"

	g "github.com/wavesplatform/gowaves/pkg/grpc/generated/waves/node/grpc"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
	"github.com/wavesplatform/gowaves/pkg/state"
)

func TestGetBaseTarget(t *testing.T) {
	params := defaultStateParams()
	params.StoreExtendedApiData = true
	st := newTestState(t, true, params, settings.MustMainNetSettings())
	ctx := withAutoCancel(t, context.Background())
	sch := createTestNetWallet(t)
	err := server.initServer(st, nil, sch)
	assert.NoError(t, err)

	conn := connectAutoClose(t, grpcTestAddr)

	cl := g.NewBlockchainApiClient(conn)

	res, err := cl.GetBaseTarget(ctx, &emptypb.Empty{})
	assert.NoError(t, err)
	// MainNet Genesis base target.
	assert.Equal(t, int64(153722867), res.BaseTarget)

	// This target is base target of block at height 3 on MainNet.
	newTarget := 171657201
	blocks, err := state.ReadMainnetBlocksToHeight(proto.Height(3))
	assert.NoError(t, err)
	_, err = st.AddDeserializedBlocks(blocks)
	assert.NoError(t, err)
	// Check new base target.
	res, err = cl.GetBaseTarget(ctx, &emptypb.Empty{})
	assert.NoError(t, err)
	assert.Equal(t, int64(newTarget), res.BaseTarget)
}

func TestGetCumulativeScore(t *testing.T) {
	params := defaultStateParams()
	st := newTestState(t, true, params, settings.MustMainNetSettings())
	ctx := withAutoCancel(t, context.Background())
	sch := createTestNetWallet(t)
	err := server.initServer(st, nil, sch)
	assert.NoError(t, err)

	conn := connectAutoClose(t, grpcTestAddr)

	cl := g.NewBlockchainApiClient(conn)

	res, err := cl.GetCumulativeScore(ctx, &emptypb.Empty{})
	assert.NoError(t, err)
	genesisTarget := uint64(153722867)
	result, err := state.CalculateScore(genesisTarget)
	assert.NoError(t, err)
	resultBytes, err := result.GobEncode()
	assert.NoError(t, err)
	assert.Equal(t, resultBytes, res.Score)
}

// TestGetActivationStatusOfDerivedFinality checks that feature 25 is reported as activated by feature 27, and that the
// voting threshold is lowered by feature 27.
func TestGetActivationStatusOfDerivedFinality(t *testing.T) {
	for _, tc := range []struct {
		name         string
		preactivated []int16
		status       g.FeatureActivationStatus_BlockchainFeatureStatus
		height       int32
		threshold    int32
	}{
		{"without feature 27", nil, g.FeatureActivationStatus_UNDEFINED, 0, 4000},
		{"with feature 27", []int16{int16(settings.ProvenInference)}, g.FeatureActivationStatus_ACTIVATED, 1, 3333},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sets := settings.MustMainNetSettings()
			sets.PreactivatedFeatures = tc.preactivated
			st := newTestState(t, true, defaultStateParams(), sets)
			require.NoError(t, server.initServer(st, nil, createTestNetWallet(t)))

			cl := g.NewBlockchainApiClient(connectAutoClose(t, grpcTestAddr))
			res, err := cl.GetActivationStatus(t.Context(), &g.ActivationStatusRequest{Height: 1})
			require.NoError(t, err)
			assert.Equal(t, tc.threshold, res.VotingThreshold)
			statuses := make(map[int32]*g.FeatureActivationStatus)
			for _, f := range res.Features {
				statuses[f.Id] = f
			}
			for _, id := range []settings.Feature{settings.DeterministicFinality, settings.ProvenInference} {
				f, ok := statuses[int32(id)]
				require.True(t, ok, "feature %d", id)
				assert.Equal(t, tc.status, f.BlockchainStatus, "feature %d", id)
				assert.Equal(t, tc.height, f.ActivationHeight, "feature %d", id)
				assert.Equal(t, g.FeatureActivationStatus_IMPLEMENTED, f.NodeStatus, "feature %d", id)
				assert.Equal(t, settings.FeaturesInfo[id].Description, f.Description)
			}
			assert.NotContains(t, statuses, int32(28))
			assert.NotContains(t, statuses, int32(29))
		})
	}
}

// TestGetActivationStatusVotingThreshold ports Scala `BlockchainApiGrpcSpec` "activation status uses the voting
// threshold at the requested height": the window is 5 and feature 27 is active from the height 2.
// The state is a mock, because votes can't activate a feature at the height 2. The thresholds of a real state with the
// same numbers are checked by TestVotesForFeatureElectionAtHeight of the state package.
func TestGetActivationStatusVotingThreshold(t *testing.T) {
	const window = 5
	thresholds := map[proto.Height]uint64{1: 5, 2: 3}
	sets := settings.MustMainNetSettings()
	sets.FeaturesVotingPeriod = window
	sets.VotesForFeatureActivation = window
	st := state.NewMockState(t)
	st.EXPECT().Height().Return(2, nil)
	st.EXPECT().BlockchainSettings().Return(sets, nil)
	st.EXPECT().VotesForFeatureElection(mock.Anything).RunAndReturn(func(height proto.Height) (uint64, error) {
		return thresholds[height], nil
	})
	st.EXPECT().AllFeatures().Return(nil, nil)
	st.EXPECT().IsActiveAtHeight(mock.Anything, mock.Anything).Return(false, nil)
	st.EXPECT().IsApprovedAtHeight(mock.Anything, mock.Anything).Return(false, nil)
	st.EXPECT().VotesNumAtHeight(mock.Anything, mock.Anything).Return(0, nil)
	require.NoError(t, server.initServer(st, nil, createTestNetWallet(t)))

	cl := g.NewBlockchainApiClient(connectAutoClose(t, grpcTestAddr))
	for height, expected := range thresholds {
		res, err := cl.GetActivationStatus(t.Context(), &g.ActivationStatusRequest{Height: int32(height)})
		require.NoError(t, err)
		assert.Equal(t, int32(window), res.VotingInterval)
		assert.Equal(t, int32(expected), res.VotingThreshold, "height %d", height)
	}
}

// TestGetActivationStatusNextCheck checks that the next check is at the last height of the voting window that contains
// the requested height, as in Scala.
func TestGetActivationStatusNextCheck(t *testing.T) {
	const window = 3
	sets := settings.MustMainNetSettings()
	sets.FeaturesVotingPeriod = window
	st := newTestState(t, true, defaultStateParams(), sets)
	blocks, err := state.ReadMainnetBlocksToHeight(proto.Height(window + 1))
	require.NoError(t, err)
	_, err = st.AddDeserializedBlocks(blocks)
	require.NoError(t, err)
	require.NoError(t, server.initServer(st, nil, createTestNetWallet(t)))

	cl := g.NewBlockchainApiClient(connectAutoClose(t, grpcTestAddr))
	for i, expected := range []int32{window, window, window, 2 * window} {
		height := int32(i + 1)
		res, stErr := cl.GetActivationStatus(t.Context(), &g.ActivationStatusRequest{Height: height})
		require.NoError(t, stErr)
		assert.Equal(t, int32(window), res.VotingInterval)
		assert.Equal(t, expected, res.NextCheck, "height %d", height)
	}
}

// TestGetActivationStatusNoVotingWindow checks the status on a custom blockchain without the size of the voting window.
func TestGetActivationStatusNoVotingWindow(t *testing.T) {
	sets := settings.MustMainNetSettings()
	sets.FeaturesVotingPeriod = 0
	st := newTestState(t, true, defaultStateParams(), sets)
	require.NoError(t, server.initServer(st, nil, createTestNetWallet(t)))

	res, err := server.GetActivationStatus(t.Context(), &g.ActivationStatusRequest{Height: 1})
	require.NoError(t, err)
	assert.Zero(t, res.VotingInterval)
	assert.Zero(t, res.NextCheck)
}

// TestGetActivationStatusSupportingBlocks checks that the votes are reported only for a feature that is neither
// approved nor activated, as in Scala. At its approval height a feature still has the votes of the finished window.
func TestGetActivationStatusSupportingBlocks(t *testing.T) {
	const (
		height    = proto.Height(5)
		undefined = int16(settings.SmallerMinimalGeneratingBalance)
		approved  = int16(settings.NG)
		activated = int16(settings.MassTransfer)
	)
	st := state.NewMockState(t)
	st.EXPECT().Height().Return(height, nil)
	st.EXPECT().BlockchainSettings().Return(settings.MustMainNetSettings(), nil)
	st.EXPECT().VotesForFeatureElection(height).Return(4, nil)
	st.EXPECT().AllFeatures().Return(nil, nil)
	st.EXPECT().IsActiveAtHeight(mock.Anything, height).RunAndReturn(func(id int16, _ proto.Height) (bool, error) {
		return id == activated, nil
	})
	st.EXPECT().ActivationHeight(activated).Return(height, nil)
	st.EXPECT().IsApprovedAtHeight(mock.Anything, height).RunAndReturn(func(id int16, _ proto.Height) (bool, error) {
		return id == approved || id == activated, nil
	})
	st.EXPECT().VotesNumAtHeight(mock.Anything, height).Return(3, nil)
	require.NoError(t, server.initServer(st, nil, createTestNetWallet(t)))

	res, err := server.GetActivationStatus(t.Context(), &g.ActivationStatusRequest{Height: int32(height)})
	require.NoError(t, err)
	votes := make(map[int32]int32)
	for _, f := range res.Features {
		votes[f.Id] = f.SupportingBlocks
	}
	assert.Equal(t, int32(3), votes[int32(undefined)])
	assert.Zero(t, votes[int32(approved)])
	assert.Zero(t, votes[int32(activated)])
}
