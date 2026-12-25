package config

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pkg/errors"

	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
	"github.com/wavesplatform/gowaves/pkg/util/common"
	"github.com/wavesplatform/gowaves/pkg/util/genesis_generator"
)

// RewardAddresses contains information about DAO and XTNBuyback addresses.
// Methods of RewardAddresses allow to represent this information in a form suitable for Go node configuration.
type RewardAddresses struct {
	DAORewardAddress  *proto.WavesAddress
	XTNBuybackAddress *proto.WavesAddress
}

// NewRewardAddresses creates RewardAddresses from two string representations of DAO and XTNBuyback addresses.
func NewRewardAddresses(daoAddress, xtnAddress string) (RewardAddresses, error) {
	r := RewardAddresses{}
	if len(daoAddress) != 0 {
		a, err := proto.NewAddressFromString(daoAddress)
		if err != nil {
			return RewardAddresses{}, errors.Wrap(err, "failed to create reward addresses")
		}
		r.DAORewardAddress = &a
	}
	if len(xtnAddress) != 0 {
		a, err := proto.NewAddressFromString(xtnAddress)
		if err != nil {
			return RewardAddresses{}, errors.Wrap(err, "failed to create reward addresses")
		}
		r.XTNBuybackAddress = &a
	}
	return r, nil
}

// BlockchainConfig is a struct that contains settings for blockchain.
// This configuration is used both for building Scala and Go configuration files.
// Also, it's used to produce a Docker container run configurations for both nodes.
type BlockchainConfig struct {
	accounts             []AccountInfo
	genesisDistributions []DistributionItem
	initialBalance       uint64
	supported            []int16
	desiredReward        uint64
	disableGoMining      bool
	disableScalaMining   bool
	quorum               int

	Settings        *settings.BlockchainSettings
	Features        []FeatureInfo
	RewardAddresses RewardAddresses
}

func NewBlockchainConfig(options ...BlockchainOption) (*BlockchainConfig, error) {
	gs, err := parseGenesisSettings()
	if err != nil {
		return nil, errors.Wrap(err, "failed to create blockchain configuration")
	}

	bs := settings.MustDefaultCustomSettings()
	bs.AddressSchemeCharacter = gs.Scheme
	bs.AverageBlockDelaySeconds = gs.AverageBlockDelay
	bs.MinBlockTime = gs.MinBlockTime
	bs.DelayDelta = gs.DelayDelta
	bs.DoubleFeaturesPeriodsAfterHeight = 0
	bs.SponsorshipSingleActivationPeriod = true
	bs.MinUpdateAssetInfoInterval = 2
	bs.FeaturesVotingPeriod = 1
	bs.VotesForFeatureActivation = 1
	bs.InitialBlockReward = defaultInitialBlockReward
	bs.BlockRewardIncrement = defaultBlockRewardIncrement
	bs.BlockRewardVotingPeriod = defaultBlockRewardVotingPeriod
	bs.BlockRewardTermAfter20 = defaultBlockRewardTermAfter20
	bs.BlockRewardTerm = defaultBlockRewardTerm
	bs.MinXTNBuyBackPeriod = defaultMinXTNBuyBackPeriod
	bs.LightNodeBlockFieldsAbsenceInterval = lightNodeBlockFieldsAbsenceInterval
	bs.GenerationPeriod = defaultGenerationPeriod
	bs.MaxEndorsements = defaultMaxEndorsements

	cfg := &BlockchainConfig{
		Settings:      bs,
		desiredReward: defaultDesiredBlockReward,
		quorum:        defaultQuorum,
	}

	if ftErr := cfg.UpdatePreactivatedFeatures(gs.PreactivatedFeatures); ftErr != nil {
		return nil, errors.Wrap(ftErr, "failed to create blockchain configuration")
	}

	// Apply additional options.
	for _, opt := range options {
		if optErr := opt(cfg); optErr != nil {
			return nil, errors.Wrap(optErr, "failed to create blockchain configuration")
		}
	}

	// Generate new genesis block, options can add genesis distributions.
	gs.Distributions = append(gs.Distributions, cfg.genesisDistributions...)
	if gErr := cfg.generateGenesis(gs); gErr != nil {
		return nil, errors.Wrap(gErr, "failed to create blockchain configuration")
	}
	return cfg, nil
}

func (c *BlockchainConfig) generateGenesis(gs *GenesisSettings) error {
	seeds := make(map[string]struct{}, len(gs.Distributions))
	for _, d := range gs.Distributions {
		if _, ok := seeds[d.SeedText]; ok {
			return errors.Errorf("duplicate seed text %q of genesis distribution", d.SeedText)
		}
		seeds[d.SeedText] = struct{}{}
	}
	ts := safeNow()
	txs, acs, err := makeTransactionAndKeyPairs(gs, ts)
	if err != nil {
		return err
	}
	var total uint64
	for _, tx := range txs {
		total, err = common.AddInt(total, tx.Amount)
		if err != nil {
			return errors.Wrap(err, "failed to calculate initial balance")
		}
	}
	bt, err := calcInitialBaseTarget(gs)
	if err != nil {
		return err
	}
	b, err := genesis_generator.GenerateGenesisBlock(gs.Scheme, txs, bt, ts)
	if err != nil {
		return err
	}
	c.Settings.Genesis = *b
	c.accounts = acs
	c.initialBalance = total
	return nil
}

// UpdatePreactivatedFeatures checks and inserts new preactivated features in BlockchainConfig.
func (c *BlockchainConfig) UpdatePreactivatedFeatures(features []FeatureInfo) error {
	for _, f := range features {
		if f.Feature <= 0 {
			return errors.Errorf("invalid feature ID '%d'", f.Feature)
		}
		if !slices.ContainsFunc(c.Features, func(fi FeatureInfo) bool {
			return fi.Feature == f.Feature
		}) {
			c.Features = append(c.Features, f)
		}
	}
	// Replace preactivated features of blockchain settings with a new set of features.
	c.Settings.PreactivatedFeatures = make([]int16, len(c.Features))
	for i, f := range c.Features {
		c.Settings.PreactivatedFeatures[i] = f.Feature
	}
	return nil
}

func (c *BlockchainConfig) SupportedFeaturesString() string {
	ss := make([]string, len(c.supported))
	for i, s := range c.supported {
		ss[i] = strconv.FormatInt(int64(s), 10)
	}
	return strings.Join(ss, ",")
}

// InitialBalanceString returns the sum of the amounts of all genesis transactions.
func (c *BlockchainConfig) InitialBalanceString() string {
	return strconv.FormatUint(c.initialBalance, 10)
}

func (c *BlockchainConfig) DesiredBlockRewardString() string {
	return strconv.FormatUint(c.desiredReward, 10)
}

func (c *BlockchainConfig) TestConfig() TestConfig {
	return TestConfig{
		Accounts:           c.accounts,
		BlockchainSettings: c.Settings,
	}
}

func (c *BlockchainConfig) DisableGoMiningString() string {
	return strconv.FormatBool(c.disableGoMining)
}

func (c *BlockchainConfig) EnableScalaMiningString() string {
	if c.disableScalaMining {
		return "no"
	}
	return "yes"
}

func (c *BlockchainConfig) QuorumString() string {
	return strconv.Itoa(c.quorum)
}

func safeNow() uint64 {
	now := time.Now().UnixMilli()
	if now < 0 {
		return 0
	}
	return uint64(now)
}
