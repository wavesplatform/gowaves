package config

import "github.com/pkg/errors"

// BlockchainOption is a function type that allows to set additional parameters to BlockchainConfig.
type BlockchainOption func(*BlockchainConfig) error

// WithRewardSettingFromFile is a BlockchainOption that allows to set reward settings from configuration file.
// Reward settings configuration file is a JSON file with the structure of `rewardSettings`.
func WithRewardSettingFromFile(path ...string) BlockchainOption {
	return func(cfg *BlockchainConfig) error {
		rs, err := NewRewardSettingsFromFile(path...)
		if err != nil {
			return errors.Wrap(err, "failed to modify reward settings")
		}
		cfg.Settings.InitialBlockReward = rs.InitialBlockReward
		cfg.Settings.BlockRewardIncrement = rs.BlockRewardIncrement
		cfg.Settings.BlockRewardVotingPeriod = rs.BlockRewardVotingPeriod
		cfg.Settings.BlockRewardTermAfter20 = rs.BlockRewardTermAfter20
		cfg.Settings.BlockRewardTerm = rs.BlockRewardTerm
		cfg.Settings.MinXTNBuyBackPeriod = rs.MinXTNBuyBackPeriod

		ras, err := NewRewardAddresses(rs.DaoAddress, rs.XtnBuybackAddress)
		if err != nil {
			return errors.Wrap(err, "failed to modify reward settings")
		}
		cfg.RewardAddresses = ras
		cfg.Settings.DAOAddress = ras.DAORewardAddress
		cfg.Settings.XTNBuybackAddress = ras.XTNBuybackAddress
		cfg.desiredReward = rs.DesiredBlockReward
		cfg.Settings.BlockRewardBoostPeriod = rs.BlockRewardBoostPeriod
		return nil
	}
}

// WithFeatureSettingFromFile is a BlockchainOption that allows to set feature settings from configuration file.
// Feature settings configuration file is a JSON file with the structure of `featureSettings`.
func WithFeatureSettingFromFile(path ...string) BlockchainOption {
	return func(cfg *BlockchainConfig) error {
		fs, err := NewFeatureSettingsFromFile(path...)
		if err != nil {
			return errors.Wrap(err, "failed to modify features settings")
		}
		cfg.supported = fs.SupportedFeatures
		if ftErr := cfg.UpdatePreactivatedFeatures(fs.PreactivatedFeatures); ftErr != nil {
			return errors.Wrap(ftErr, "failed to modify preactivated features")
		}
		return nil
	}
}

// WithPaymentsSettingFromFile is a BlockchainOption that allows to set payment settings from configuration file.
// Payment settings configuration file is a JSON file with the structure of `paymentSettings`.
func WithPaymentsSettingFromFile(path ...string) BlockchainOption {
	return func(cfg *BlockchainConfig) error {
		fs, err := NewPaymentSettingsFromFile(path...)
		if err != nil {
			return errors.Wrap(err, "failed to modify payments settings")
		}
		cfg.Settings.PaymentsFixAfterHeight = fs.PaymentsFixAfterHeight
		cfg.Settings.InternalInvokePaymentsValidationAfterHeight = fs.InternalInvokePaymentsValidationAfterHeight
		cfg.Settings.InternalInvokeCorrectFailRejectBehaviourAfterHeight =
			fs.InternalInvokeCorrectFailRejectBehaviourAfterHeight
		cfg.Settings.InvokeNoZeroPaymentsAfterHeight = fs.InvokeNoZeroPaymentsAfterHeight
		return nil
	}
}

// WithNoScalaMining disables mining on the Scala node.
func WithNoScalaMining() BlockchainOption {
	return func(cfg *BlockchainConfig) error {
		cfg.disableScalaMining = true
		return nil
	}
}

// WithNoGoMining disables mining on the Go node.
func WithNoGoMining() BlockchainOption {
	return func(cfg *BlockchainConfig) error {
		cfg.disableGoMining = true
		return nil
	}
}

// WithPreactivatedFeatures adds features to preactivated features.
func WithPreactivatedFeatures(features []FeatureInfo) BlockchainOption {
	return func(cfg *BlockchainConfig) error {
		if ftErr := cfg.UpdatePreactivatedFeatures(features); ftErr != nil {
			return errors.Wrap(ftErr, "failed to modify preactivated features")
		}
		return nil
	}
}

// WithAbsencePeriod sets the length of the period between the activation of LightNode
// and the height at which blocks without the new fields are considered invalid.
func WithAbsencePeriod(period uint64) BlockchainOption {
	return func(cfg *BlockchainConfig) error {
		cfg.Settings.LightNodeBlockFieldsAbsenceInterval = period
		return nil
	}
}

// WithQuorum sets the quorum (number of connected peers) required to start block generation.
func WithQuorum(quorum int) BlockchainOption {
	return func(cfg *BlockchainConfig) error {
		if quorum < 0 {
			return errors.Errorf("invalid quorum size %d", quorum)
		}
		cfg.quorum = quorum
		return nil
	}
}

func WithGenerationPeriod(generationPeriod uint64) BlockchainOption {
	return func(cfg *BlockchainConfig) error {
		if generationPeriod == 0 {
			return errors.Errorf("invalid generation period %d", generationPeriod)
		}
		cfg.Settings.GenerationPeriod = generationPeriod
		return nil
	}
}

// WithGenesisDistributions adds accounts to the genesis block. Every item must have a unique non-empty seed text
// and a positive amount.
func WithGenesisDistributions(items ...DistributionItem) BlockchainOption {
	return func(cfg *BlockchainConfig) error {
		for _, it := range items {
			if it.SeedText == "" {
				return errors.New("empty seed text of genesis distribution")
			}
			if it.Amount == 0 {
				return errors.Errorf("zero amount of genesis distribution with seed text %q", it.SeedText)
			}
		}
		cfg.genesisDistributions = append(cfg.genesisDistributions, items...)
		return nil
	}
}
