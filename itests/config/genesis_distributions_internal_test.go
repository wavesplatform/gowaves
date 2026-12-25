package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/settings"
)

func TestWithGenesisDistributions(t *testing.T) {
	for _, test := range []struct {
		name  string
		items []DistributionItem
		err   string
	}{
		{
			name:  "valid items are added",
			items: []DistributionItem{{SeedText: "a", Amount: 1}, {SeedText: "b", Amount: 2, MiningType: NoMining}},
		},
		{
			name:  "empty seed text",
			items: []DistributionItem{{SeedText: "a", Amount: 1}, {SeedText: "", Amount: 2}},
			err:   "empty seed text of genesis distribution",
		},
		{
			name:  "zero amount",
			items: []DistributionItem{{SeedText: "a", Amount: 0}},
			err:   "zero amount of genesis distribution with seed text \"a\"",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := &BlockchainConfig{}
			err := WithGenesisDistributions(test.items...)(cfg)
			if test.err != "" {
				assert.EqualError(t, err, test.err)
				assert.Empty(t, cfg.genesisDistributions)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, test.items, cfg.genesisDistributions)
		})
	}
}

func TestGenerateGenesis(t *testing.T) {
	newGenesisSettings := func(items ...DistributionItem) *GenesisSettings {
		return &GenesisSettings{
			Scheme:               'L',
			AverageBlockDelay:    10,
			MinBlockTime:         5000,
			Distributions:        items,
			PreactivatedFeatures: []FeatureInfo{{Feature: 8}, {Feature: 15}},
		}
	}
	miner := DistributionItem{SeedText: "miner", Amount: 10000000000000, MiningType: GoMining}
	extra := DistributionItem{SeedText: "extra", Amount: 1050_00000000, MiningType: NoMining}

	t.Run("initial balance is the sum of genesis amounts", func(t *testing.T) {
		cfg := &BlockchainConfig{Settings: settings.MustDefaultCustomSettings()}
		require.NoError(t, cfg.generateGenesis(newGenesisSettings(miner)))
		bt := cfg.Settings.Genesis.BaseTarget
		assert.Equal(t, "10000000000000", cfg.InitialBalanceString())

		cfg = &BlockchainConfig{Settings: settings.MustDefaultCustomSettings()}
		require.NoError(t, cfg.generateGenesis(newGenesisSettings(miner, extra)))
		assert.Equal(t, "10105000000000", cfg.InitialBalanceString())
		assert.Len(t, cfg.accounts, 2)
		assert.Equal(t, extra.Amount, cfg.accounts[1].Amount)
		assert.Equal(t, bt, cfg.Settings.Genesis.BaseTarget, "non-mining account must not change the base target")
	})

	t.Run("duplicate seed text", func(t *testing.T) {
		cfg := &BlockchainConfig{Settings: settings.MustDefaultCustomSettings()}
		dup := DistributionItem{SeedText: miner.SeedText, Amount: 1, MiningType: NoMining}
		err := cfg.generateGenesis(newGenesisSettings(miner, extra, dup))
		assert.EqualError(t, err, "duplicate seed text \"miner\" of genesis distribution")
	})
}
