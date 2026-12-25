package consensus

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

type timeMock struct{}

func (t timeMock) Now() time.Time { return time.Now().UTC() }

func TestValidator_ShouldIncludeNewBlockFieldsOfLightNodeFeature(t *testing.T) {
	tests := []struct {
		lightNodeIsActiveAtHeight           bool
		lightNodeActivationHeight           uint64
		lightNodeBlockFieldsAbsenceInterval uint64
		blockHeight                         uint64
		expectedResult                      bool
	}{
		{
			lightNodeIsActiveAtHeight:           false,
			lightNodeActivationHeight:           0,
			lightNodeBlockFieldsAbsenceInterval: 0,
			blockHeight:                         1,
			expectedResult:                      false,
		},
		{
			lightNodeIsActiveAtHeight:           true,
			lightNodeActivationHeight:           1,
			lightNodeBlockFieldsAbsenceInterval: 1,
			blockHeight:                         2,
			expectedResult:                      true,
		},
		{
			lightNodeIsActiveAtHeight:           true,
			lightNodeActivationHeight:           10,
			lightNodeBlockFieldsAbsenceInterval: 5,
			blockHeight:                         14,
			expectedResult:                      false,
		},
		{
			lightNodeIsActiveAtHeight:           true,
			lightNodeActivationHeight:           10,
			lightNodeBlockFieldsAbsenceInterval: 5,
			blockHeight:                         16,
			expectedResult:                      true,
		},
	}
	for i, tt := range tests {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			m := NewMockstateInfoProvider(t)
			m.EXPECT().NewestIsActiveAtHeight(mock.Anything, mock.Anything).RunAndReturn(
				func(featureID int16, height uint64) (bool, error) {
					require.Equal(t, int16(settings.LightNode), featureID)
					require.Equal(t, tt.blockHeight, height)
					return tt.lightNodeIsActiveAtHeight, nil
				}).Maybe()
			m.EXPECT().NewestActivationHeight(mock.Anything).RunAndReturn(
				func(featureID int16) (uint64, error) {
					require.Equal(t, int16(settings.LightNode), featureID)
					return tt.lightNodeActivationHeight, nil
				}).Maybe()
			sets := settings.MustTestNetSettings() // copy of Testnet settings
			sets.LightNodeBlockFieldsAbsenceInterval = tt.lightNodeBlockFieldsAbsenceInterval
			v := NewValidator(m, sets, timeMock{})
			result, err := v.ShouldIncludeNewBlockFieldsOfLightNodeFeature(tt.blockHeight)
			require.NoError(t, err)
			assert.Equal(t, tt.expectedResult, result)
		})
	}
}

func TestValidator_validateLightNodeBlockFields(t *testing.T) {
	tests := []struct {
		lightNodeIsActiveAtHeight           bool
		lightNodeActivationHeight           uint64
		lightNodeBlockFieldsAbsenceInterval uint64
		blockHeight                         uint64
		blockHeader                         proto.BlockHeader
		error                               string
	}{
		{
			lightNodeIsActiveAtHeight:           false,
			lightNodeActivationHeight:           0,
			lightNodeBlockFieldsAbsenceInterval: 0,
			blockHeight:                         1,
			blockHeader: proto.BlockHeader{
				StateHash: new(crypto.Digest),
			},
			error: "LightNode feature is not activated at height 1: new block fields of light node feature are not allowed at block height 1", //nolint:lll
		},
		{
			lightNodeIsActiveAtHeight:           false,
			lightNodeActivationHeight:           0,
			lightNodeBlockFieldsAbsenceInterval: 0,
			blockHeight:                         1,
			blockHeader: proto.BlockHeader{
				ChallengedHeader: new(proto.ChallengedHeader),
			},
			error: "LightNode feature is not activated at height 1: new block fields of light node feature are not allowed at block height 1", //nolint:lll
		},
		{
			lightNodeIsActiveAtHeight:           true,
			lightNodeActivationHeight:           1,
			lightNodeBlockFieldsAbsenceInterval: 1,
			blockHeight:                         1,
			blockHeader: proto.BlockHeader{
				StateHash: new(crypto.Digest),
			},
			error: "for height 1 absence interval 1 is not passed yet since LightNode activation at height 1: new block fields of light node feature are not allowed at block height 1", //nolint:lll
		},
		{
			lightNodeIsActiveAtHeight:           true,
			lightNodeActivationHeight:           1,
			lightNodeBlockFieldsAbsenceInterval: 1,
			blockHeight:                         1,
			blockHeader: proto.BlockHeader{
				ChallengedHeader: new(proto.ChallengedHeader),
			},
			error: "for height 1 absence interval 1 is not passed yet since LightNode activation at height 1: new block fields of light node feature are not allowed at block height 1", //nolint:lll
		},
		{
			lightNodeIsActiveAtHeight:           false,
			lightNodeActivationHeight:           0,
			lightNodeBlockFieldsAbsenceInterval: 0,
			blockHeight:                         1,
			blockHeader:                         proto.BlockHeader{},
			error:                               "",
		},
		{
			lightNodeIsActiveAtHeight:           true,
			lightNodeActivationHeight:           1,
			lightNodeBlockFieldsAbsenceInterval: 1,
			blockHeight:                         2,
			blockHeader:                         proto.BlockHeader{},
			error:                               "new block fields of light node feature should be included at block height 2",
		},
		{
			lightNodeIsActiveAtHeight:           true,
			lightNodeActivationHeight:           1,
			lightNodeBlockFieldsAbsenceInterval: 1,
			blockHeight:                         2,
			blockHeader: proto.BlockHeader{
				ChallengedHeader: new(proto.ChallengedHeader),
			},
			error: "new block fields of light node feature should be included at block height 2",
		},
		{
			lightNodeIsActiveAtHeight:           true,
			lightNodeActivationHeight:           1,
			lightNodeBlockFieldsAbsenceInterval: 1,
			blockHeight:                         2,
			blockHeader: proto.BlockHeader{
				StateHash: new(crypto.Digest),
			},
			error: "",
		},
	}
	for i, tt := range tests {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			sip := NewMockstateInfoProvider(t)
			sip.EXPECT().NewestIsActiveAtHeight(mock.Anything, mock.Anything).RunAndReturn(
				func(featureID int16, height uint64) (bool, error) {
					require.Equal(t, int16(settings.LightNode), featureID)
					require.Equal(t, tt.blockHeight, height)
					return tt.lightNodeIsActiveAtHeight, nil
				}).Maybe()
			sip.EXPECT().NewestActivationHeight(mock.Anything).RunAndReturn(
				func(featureID int16) (uint64, error) {
					require.Equal(t, int16(settings.LightNode), featureID)
					return tt.lightNodeActivationHeight, nil
				}).Maybe()
			sets := settings.MustTestNetSettings() // copy of Testnet settings
			sets.LightNodeBlockFieldsAbsenceInterval = tt.lightNodeBlockFieldsAbsenceInterval
			v := NewValidator(sip, sets, timeMock{})
			err := v.validateLightNodeBlockFields(&tt.blockHeader, tt.blockHeight)
			if tt.error == "" {
				assert.NoError(t, err)
			} else {
				assert.EqualError(t, err, tt.error)
			}
		})
	}
}

func validProtoHeader() proto.BlockHeader {
	sh := crypto.Digest{1, 2, 3}
	return proto.BlockHeader{
		Version:            proto.ProtobufBlockVersion,
		GenSignature:       make([]byte, crypto.ProofSize),
		Features:           []int16{99, 100},
		GeneratorPublicKey: crypto.PublicKey{1},
		StateHash:          &sh,
	}
}

func TestValidateBlockHeaderFields(t *testing.T) {
	tooManyVotes := make([]int16, maxFeaturesInBlock+1)
	for i := range tooManyVotes {
		tooManyVotes[i] = int16(i + 1)
	}
	maxVotes := tooManyVotes[:maxFeaturesInBlock]
	for _, tc := range []struct {
		name   string
		modify func(h *proto.BlockHeader)
		err    string
	}{
		{name: "valid", modify: func(*proto.BlockHeader) {}},
		{name: "no votes", modify: func(h *proto.BlockHeader) { h.Features = nil }},
		{name: "max votes", modify: func(h *proto.BlockHeader) { h.Features = maxVotes }},
		{name: "negative votes sorted as signed", modify: func(h *proto.BlockHeader) { h.Features = []int16{-1, 1} }},
		{
			name:   "duplicate votes",
			modify: func(h *proto.BlockHeader) { h.Features = []int16{100, 100} },
			err:    "duplicates in feature votes",
		},
		{
			name:   "unsorted votes",
			modify: func(h *proto.BlockHeader) { h.Features = []int16{100, 99} },
			err:    "unsorted feature votes",
		},
		{
			name:   "unsorted duplicate votes",
			modify: func(h *proto.BlockHeader) { h.Features = []int16{100, 99, 100} },
			err:    "duplicates in feature votes",
		},
		{
			name:   "too many votes",
			modify: func(h *proto.BlockHeader) { h.Features = tooManyVotes },
			err:    "block could not contain more than 64 feature votes",
		},
		{
			name:   "short VRF generation signature",
			modify: func(h *proto.BlockHeader) { h.GenSignature = make([]byte, crypto.DigestSize) },
			err:    "incorrect generation signature length 32, expected 96",
		},
		{
			name:   "empty generation signature",
			modify: func(h *proto.BlockHeader) { h.GenSignature = nil },
			err:    "incorrect generation signature length 0, expected 96",
		},
		{
			name: "legacy generation signature",
			modify: func(h *proto.BlockHeader) {
				h.Version = proto.RewardBlockVersion
				h.GenSignature = make([]byte, crypto.DigestSize)
			},
		},
		{
			name: "long legacy generation signature",
			modify: func(h *proto.BlockHeader) {
				h.Version = proto.NgBlockVersion
				h.GenSignature = make([]byte, crypto.ProofSize)
			},
			err: "incorrect generation signature length 96, expected 32",
		},
		{
			name: "unsorted votes in legacy block",
			modify: func(h *proto.BlockHeader) {
				h.Version = proto.NgBlockVersion
				h.GenSignature = make([]byte, crypto.DigestSize)
				h.Features = []int16{100, 99}
			},
		},
		{
			name: "duplicate votes in legacy block",
			modify: func(h *proto.BlockHeader) {
				h.Version = proto.NgBlockVersion
				h.GenSignature = make([]byte, crypto.DigestSize)
				h.Features = []int16{100, 100}
			},
			err: "duplicates in feature votes",
		},
		{
			name: "votes in plain block",
			modify: func(h *proto.BlockHeader) {
				h.Version = proto.PlainBlockVersion
				h.GenSignature = make([]byte, crypto.DigestSize)
			},
			err: "block version 2 could not contain feature votes",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := validProtoHeader()
			tc.modify(&h)
			err := validateBlockHeaderFields(&h)
			if tc.err == "" {
				assert.NoError(t, err)
			} else {
				assert.EqualError(t, err, tc.err)
			}
		})
	}
}

func TestValidator_ValidateHeaderBeforeBlockApplying_FinalityImprovementsHeaderRules(t *testing.T) {
	const blockchainHeight = proto.Height(41) // the block is applied at height 42
	withVotes := func(votes ...int16) proto.BlockHeader {
		h := validProtoHeader()
		h.Features = votes
		return h
	}
	challengedWithGenSig := func(genSig []byte, challengedVotes ...int16) proto.BlockHeader {
		h := validProtoHeader()
		h.ChallengedHeader = &proto.ChallengedHeader{
			GenSignature:       genSig,
			Features:           challengedVotes,
			GeneratorPublicKey: crypto.PublicKey{2},
		}
		return h
	}
	challenged := func(challengedVotes ...int16) proto.BlockHeader {
		return challengedWithGenSig(make([]byte, crypto.ProofSize), challengedVotes...)
	}
	for _, tc := range []struct {
		name   string
		header proto.BlockHeader
		err    string
	}{
		{name: "sorted votes", header: withVotes(99, 100)},
		{name: "duplicate votes", header: withVotes(100, 100), err: "duplicates in feature votes"},
		{name: "unsorted votes", header: withVotes(100, 99), err: "unsorted feature votes"},
		{name: "challenged header with sorted votes", header: challenged(99, 100)},
		{
			name:   "challenged header with unsorted votes",
			header: challenged(100, 99),
			err:    "invalid challenged block header: unsorted feature votes",
		},
		{
			name:   "challenged header with duplicate votes",
			header: challenged(100, 100),
			err:    "invalid challenged block header: duplicates in feature votes",
		},
		{
			name:   "challenged header with short generation signature",
			header: challengedWithGenSig(make([]byte, crypto.DigestSize), 99, 100),
			err:    "invalid challenged block header: incorrect generation signature length 32, expected 96",
		},
		{
			name:   "challenged header with empty generation signature",
			header: challengedWithGenSig(nil, 99, 100),
			err:    "invalid challenged block header: incorrect generation signature length 0, expected 96",
		},
	} {
		for _, rulesOn := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/rules=%t", tc.name, rulesOn), func(t *testing.T) {
				m := NewMockstateInfoProvider(t)
				m.EXPECT().NewestIsActiveAtHeight(mock.Anything, blockchainHeight+1).RunAndReturn(
					func(featureID int16, _ uint64) (bool, error) {
						return featureID == int16(settings.LightNode), nil
					}).Maybe()
				m.EXPECT().NewestActivationHeight(int16(settings.LightNode)).Return(1, nil).Maybe()
				m.EXPECT().NewestAccountHasScript(mock.Anything).Return(false, nil)
				m.EXPECT().NewestIsProvenInferenceActiveAtHeight(blockchainHeight+1).Return(rulesOn, nil).Once()
				sets := settings.MustDefaultCustomSettings()
				sets.LightNodeBlockFieldsAbsenceInterval = 0
				v := NewValidator(m, sets, timeMock{})
				err := v.ValidateHeaderBeforeBlockApplying(&tc.header, blockchainHeight)
				if tc.err == "" || !rulesOn {
					assert.NoError(t, err)
				} else {
					assert.ErrorContains(t, err, "block header validation failed: "+tc.err)
				}
			})
		}
	}
}

// TestValidator_ValidateHeaderBeforeBlockApplying_Voting checks that the rules for the finalization voting are applied
// to the block and to the original block of a challenge.
func TestValidator_ValidateHeaderBeforeBlockApplying_Voting(t *testing.T) {
	const (
		blockchainHeight = proto.Height(41) // the block is applied at height 42
		challengedErr    = "finalization voting validation of challenged block failed"
	)
	empty := new(proto.FinalizationVoting)
	valid := &proto.FinalizationVoting{ConflictEndorsements: make([]proto.BlockEndorsement, 1), FinalizedBlockHeight: 1}
	for _, tc := range []struct {
		name                         string
		voting, challenged           *proto.FinalizationVoting
		votingErr, notActivatedError string
	}{
		{name: "no voting"},
		{name: "voting", voting: valid, notActivatedError: "feature is not activated"},
		{name: "empty voting", voting: empty,
			votingErr: "has empty finalization voting", notActivatedError: "feature is not activated"},
		{name: "challenged voting", challenged: valid, notActivatedError: challengedErr},
		{name: "empty challenged voting", challenged: empty, votingErr: challengedErr, notActivatedError: challengedErr},
	} {
		for _, activated := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/activated=%t", tc.name, activated), func(t *testing.T) {
				h := validProtoHeader()
				h.FinalizationVoting = tc.voting
				h.ChallengedHeader = &proto.ChallengedHeader{
					NxtConsensus: h.NxtConsensus, GeneratorPublicKey: crypto.PublicKey{2}, FinalizationVoting: tc.challenged,
				}
				m := NewMockstateInfoProvider(t)
				m.EXPECT().NewestIsActiveAtHeight(mock.Anything, blockchainHeight+1).RunAndReturn(
					func(featureID int16, _ uint64) (bool, error) {
						return featureID != int16(settings.DeterministicFinality) || activated, nil
					})
				m.EXPECT().NewestActivationHeight(int16(settings.LightNode)).Return(1, nil)
				m.EXPECT().NewestAccountHasScript(mock.Anything).Return(false, nil)
				m.EXPECT().NewestIsProvenInferenceActiveAtHeight(blockchainHeight+1).Return(false, nil)
				sets := settings.MustDefaultCustomSettings()
				sets.LightNodeBlockFieldsAbsenceInterval = 0
				err := NewValidator(m, sets, timeMock{}).ValidateHeaderBeforeBlockApplying(&h, blockchainHeight)
				expected := tc.notActivatedError
				if activated {
					expected = tc.votingErr
				}
				if expected == "" {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, expected)
				}
			})
		}
	}
}

// TestValidator_ValidateHeaderBeforeBlockApplying_ScriptedMiner checks that before Ride V6 neither the generator of
// the block nor the generator of the challenged block can have a script.
func TestValidator_ValidateHeaderBeforeBlockApplying_ScriptedMiner(t *testing.T) {
	const (
		blockchainHeight = proto.Height(41) // the block is applied at height 42
		scriptedErr      = "mining with scripted account isn't allowed"
	)
	miner, challenged := crypto.PublicKey{1}, crypto.PublicKey{2}
	for _, tc := range []struct {
		name     string
		scripted crypto.PublicKey
		err      string
	}{
		{"generator of the block", miner, "miner account validation failed: " + scriptedErr},
		{"generator of the challenged block", challenged,
			"miner account validation of challenged block failed: " + scriptedErr},
	} {
		for _, rideV6 := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/rideV6=%t", tc.name, rideV6), func(t *testing.T) {
				sets := settings.MustDefaultCustomSettings()
				sets.LightNodeBlockFieldsAbsenceInterval = 0
				scripted, err := proto.NewAddressFromPublicKey(sets.AddressSchemeCharacter, tc.scripted)
				require.NoError(t, err)
				h := validProtoHeader()
				h.GeneratorPublicKey = miner
				h.ChallengedHeader = &proto.ChallengedHeader{
					NxtConsensus: h.NxtConsensus, GeneratorPublicKey: challenged,
				}
				m := NewMockstateInfoProvider(t)
				m.EXPECT().NewestIsActiveAtHeight(mock.Anything, blockchainHeight+1).RunAndReturn(
					func(featureID int16, _ uint64) (bool, error) {
						return featureID != int16(settings.RideV6) || rideV6, nil
					})
				m.EXPECT().NewestAccountHasScript(mock.Anything).RunAndReturn(
					func(addr proto.WavesAddress) (bool, error) { return addr == scripted, nil })
				m.EXPECT().NewestActivationHeight(int16(settings.LightNode)).Return(1, nil).Maybe()
				m.EXPECT().NewestIsProvenInferenceActiveAtHeight(blockchainHeight+1).Return(false, nil).Maybe()
				err = NewValidator(m, sets, timeMock{}).ValidateHeaderBeforeBlockApplying(&h, blockchainHeight)
				if rideV6 {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, tc.err)
				}
			})
		}
	}
}
