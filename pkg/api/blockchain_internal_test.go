package api

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/services"
	"github.com/wavesplatform/gowaves/pkg/settings"
	"github.com/wavesplatform/gowaves/pkg/state"
)

// TestNodeApi_BlockchainRewards checks that both handlers return the values of the requested height, and the
// configured addresses regardless of the activated features, like Scala RewardApiRoute does.
func TestNodeApi_BlockchainRewards(t *testing.T) {
	const (
		topHeight          = proto.Height(8)
		activationHeight27 = proto.Height(8)
		notActivated       = proto.Height(math.MaxUint64)
		waves              = uint64(proto.PriceConstant)
	)
	rewards := map[proto.Height]uint64{7: 6 * waves, 8: 30 * waves}
	amounts := map[proto.Height]uint64{7: 1006 * waves, 8: 1036 * waves}
	votes := map[proto.Height]proto.RewardVotes{7: {Increase: 1}, 8: {Decrease: 2}}

	mainNet := settings.MustMainNetSettings()
	require.NotNil(t, mainNet.DAOAddress)
	require.NotNil(t, mainNet.XTNBuybackAddress)
	noAddresses := settings.MustMainNetSettings()
	noAddresses.DAOAddress = nil
	noAddresses.XTNBuybackAddress = nil

	for _, test := range []struct {
		name               string
		sets               *settings.BlockchainSettings
		height             proto.Height
		byHeight           bool
		height19, height21 proto.Height
	}{
		{"top height", mainNet, topHeight, false, notActivated, notActivated},
		{"top height with features 19 and 21", mainNet, topHeight, false, 2, 3},
		{"top height without addresses", noAddresses, topHeight, false, 2, notActivated},
		{"activation height of feature 27", mainNet, topHeight, true, notActivated, 3},
		{"height before feature 27", mainNet, topHeight - 1, true, notActivated, notActivated},
	} {
		t.Run(test.name, func(t *testing.T) {
			heights := map[settings.Feature]proto.Height{ //nolint:exhaustive // only relevant features
				settings.BlockReward:             1,
				settings.CappedRewards:           notActivated,
				settings.BlockRewardDistribution: test.height19,
				settings.XTNBuyBackCessation:     test.height21,
				settings.ProvenInference:         activationHeight27,
			}
			st := state.NewMockState(t)
			st.EXPECT().Height().Return(topHeight, nil).Maybe()
			st.EXPECT().IsActiveAtHeight(mock.Anything, test.height).RunAndReturn(
				func(featureID int16, h proto.Height) (bool, error) {
					return h >= heights[settings.Feature(featureID)], nil
				})
			st.EXPECT().ActivationHeight(int16(settings.BlockReward)).Return(1, nil)
			st.EXPECT().BlockchainSettings().Return(test.sets, nil)
			st.EXPECT().RewardAtHeight(test.height).Return(rewards[test.height], nil)
			st.EXPECT().RewardVotes(test.height).Return(votes[test.height], nil)
			st.EXPECT().TotalWavesAmount(test.height).Return(amounts[test.height], nil)

			app, err := NewApp("", nil, services.Services{State: st, Scheme: proto.MainNetScheme}, test.sets)
			require.NoError(t, err)
			a := NewNodeAPI(app, st)
			r := chi.NewRouter()
			r.Get("/blockchain/rewards", func(w http.ResponseWriter, r *http.Request) {
				assert.NoError(t, a.blockchainRewards(w, r))
			})
			r.Get("/blockchain/rewards/{height}", func(w http.ResponseWriter, r *http.Request) {
				assert.NoError(t, a.blockchainRewardsAtHeight(w, r))
			})
			url := "/blockchain/rewards"
			if test.byHeight {
				url += "/" + strconv.FormatUint(test.height, 10)
			}
			resp := httptest.NewRecorder()
			r.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, url, nil))

			var actual rewardInfoResponse
			require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &actual))
			assert.Equal(t, rewardInfoResponse{
				Height:              test.height,
				TotalWavesAmount:    amounts[test.height],
				CurrentReward:       rewards[test.height],
				MinIncrement:        50_000_000,
				Term:                100_000,
				NextCheck:           100_000,
				VotingIntervalStart: 90_001,
				VotingInterval:      10_000,
				VotingThreshold:     5_001,
				Votes:               votes[test.height],
				DAOAddress:          test.sets.DAOAddress,
				XTNBuybackAddress:   test.sets.XTNBuybackAddress,
			}, actual)
		})
	}
}
