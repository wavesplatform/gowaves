package settings

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto"
)

func TestBlockchainSettings(t *testing.T) {
	doTest := func(fileName string, bt BlockchainType) func(t *testing.T) {
		return func(t *testing.T) {
			expected, err := os.ReadFile(fileName)
			require.NoError(t, err)

			s := mustLoadEmbeddedSettings(bt) // intentionally checking must function
			actual, err := json.Marshal(s)
			require.NoError(t, err)

			assert.JSONEq(t, string(expected), string(actual))
		}
	}
	t.Run("stagenet", doTest(stagenetFile, StageNet))
	t.Run("testnet", doTest(testnetFile, TestNet))
	t.Run("mainnet", doTest(mainnetFile, MainNet))
}

func TestRewardAddressesOfEmbeddedSettings(t *testing.T) {
	for _, test := range []struct {
		blockchain BlockchainType
		dao        string
		xtn        string
	}{
		{MainNet, "3PEgG7eZHLFhcfsTSaYxgRhZsh4AxMvA4Ms", "3PFjHWuH6WXNJbwnfLHqNFBpwBS5dkYjTfv"},
		{TestNet, "3Myb6G8DkdBb8YcZzhrky65HrmiNuac3kvS", "3N13KQpdY3UU7JkWUBD9kN7t7xuUgeyYMTT"},
		{StageNet, "3MaFVH1vTv18FjBRugSRebx259D7xtRh9ic", "3MbhiRiLFLJ1EVKNP9npRszcLLQDjwnFfZM"},
	} {
		t.Run(test.dao, func(t *testing.T) {
			s := mustLoadEmbeddedSettings(test.blockchain)
			require.NotNil(t, s.DAOAddress)
			assert.Equal(t, test.dao, s.DAOAddress.String())
			require.NotNil(t, s.XTNBuybackAddress)
			assert.Equal(t, test.xtn, s.XTNBuybackAddress.String())
		})
	}
}

func TestHearthRegistryAddressOfEmbeddedSettings(t *testing.T) {
	for _, test := range []struct {
		name       string
		blockchain BlockchainType
		registry   string // Empty if the address is not set.
	}{
		{"mainnet", MainNet, ""},
		{"testnet", TestNet, "3N65eznrQtQZ4TvDoZdkDciT3GC1wpW1rBb"},
		{"stagenet", StageNet, "3MWSH3yxv6ctdL1hDPrbzFi5mg2Drhwp7hv"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := mustLoadEmbeddedSettings(test.blockchain)
			if test.registry == "" {
				assert.Nil(t, s.HearthRegistryAddress)
				return
			}
			require.NotNil(t, s.HearthRegistryAddress)
			assert.Equal(t, test.registry, s.HearthRegistryAddress.String())
			ok, err := s.HearthRegistryAddress.Valid(s.AddressSchemeCharacter)
			require.NoError(t, err)
			assert.True(t, ok)
		})
	}
}

func TestDeprecatedRewardAddressesMigration(t *testing.T) {
	const (
		dao = "3PEgG7eZHLFhcfsTSaYxgRhZsh4AxMvA4Ms"
		xtn = "3PFjHWuH6WXNJbwnfLHqNFBpwBS5dkYjTfv"
	)
	settingsJSON := func(body string) string {
		return `{"block_reward_term": 100000, "block_reward_voting_period": 10000, ` +
			`"block_reward_term_after_20": 50000` + body + `}`
	}
	for _, test := range []struct {
		name string
		body string
		dao  string
		xtn  string
		err  string
	}{
		{
			name: "both addresses",
			body: `, "reward_addresses": ["` + dao + `", "` + xtn + `"], "reward_addresses_after_21": ["` + dao + `"]`,
			dao:  dao, xtn: xtn,
		},
		{
			name: "DAO address only",
			body: `, "reward_addresses": ["` + dao + `"], "reward_addresses_after_21": ["` + dao + `"]`,
			dao:  dao,
		},
		{
			name: "no addresses at all",
			body: `, "reward_addresses": [], "reward_addresses_after_21": []`,
		},
		{
			name: "ambiguous single address",
			body: `, "reward_addresses": ["` + xtn + `"], "reward_addresses_after_21": []`,
			err:  "use explicit 'dao_address' and 'xtn_buyback_address' settings instead",
		},
		{
			name: "ambiguous pair of addresses",
			body: `, "reward_addresses": ["` + dao + `", "` + xtn + `"], "reward_addresses_after_21": []`,
			err:  "use explicit 'dao_address' and 'xtn_buyback_address' settings instead",
		},
		{
			name: "deprecated and new settings combined",
			body: `, "reward_addresses": ["` + dao + `"], "reward_addresses_after_21": ["` + dao + `"], ` +
				`"dao_address": "` + dao + `"`,
			err: "cannot be combined with 'dao_address' or 'xtn_buyback_address' settings",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var s BlockchainSettings
			err := json.Unmarshal([]byte(settingsJSON(test.body)), &s)
			if test.err != "" {
				assert.ErrorContains(t, err, test.err)
				return
			}
			require.NoError(t, err)

			if test.dao == "" {
				assert.Nil(t, s.DAOAddress)
			} else {
				require.NotNil(t, s.DAOAddress)
				assert.Equal(t, test.dao, s.DAOAddress.String())
			}
			if test.xtn == "" {
				assert.Nil(t, s.XTNBuybackAddress)
			} else {
				require.NotNil(t, s.XTNBuybackAddress)
				assert.Equal(t, test.xtn, s.XTNBuybackAddress.String())
			}
		})
	}
}

func TestMinXTNBuyBackPeriodDefault(t *testing.T) {
	const body = `{"block_reward_term": 100000, "block_reward_voting_period": 10000, ` +
		`"block_reward_term_after_20": 50000}`

	// An omitted period must not cease the XTN buy-back, the same way the Scala node does it.
	s, err := ReadBlockchainSettings(strings.NewReader(body))
	require.NoError(t, err)
	assert.Equal(t, uint64(defaultMinXTNBuyBackPeriod), s.MinXTNBuyBackPeriod)

	assert.Equal(t, uint64(defaultMinXTNBuyBackPeriod), MustDefaultCustomSettings().MinXTNBuyBackPeriod)
}

func TestHearthRegistryAddress(t *testing.T) {
	const scheme = proto.CustomNetScheme
	pk := crypto.MustPublicKeyFromBase58("5TBjL2VdL1XmXq5dC4SYMeH5sVCGmMTeBNNYqWCuEXMn")
	registry := proto.MustAddressFromPublicKey(scheme, pk).String()
	otherNet := proto.MustAddressFromPublicKey(proto.TestNetScheme, pk).String()
	brokenChecksum := proto.MustAddressFromPublicKey(scheme, pk)
	brokenChecksum[proto.WavesAddressSize-1]++

	read := func(field string) (*BlockchainSettings, error) {
		return ReadBlockchainSettings(strings.NewReader(fmt.Sprintf(
			`{"block_reward_term": 100000, "block_reward_voting_period": 10000, `+
				`"block_reward_term_after_20": 50000, "address_scheme_character": %d%s}`, scheme, field)))
	}

	t.Run("set", func(t *testing.T) {
		s, err := read(`, "hearth_registry_address": "` + registry + `"`)
		require.NoError(t, err)
		require.NotNil(t, s.HearthRegistryAddress)
		assert.Equal(t, registry, s.HearthRegistryAddress.String())

		js, err := json.Marshal(s.FunctionalitySettings)
		require.NoError(t, err)
		assert.Contains(t, string(js), `"hearth_registry_address":"`+registry+`"`)
	})
	t.Run("absent", func(t *testing.T) {
		for _, field := range []string{"", `, "hearth_registry_address": null`} {
			s, err := read(field)
			require.NoError(t, err)
			assert.Nil(t, s.HearthRegistryAddress)

			js, err := json.Marshal(s.FunctionalitySettings)
			require.NoError(t, err)
			assert.NotContains(t, string(js), "hearth_registry_address")
		}
	})
	t.Run("absent by default", func(t *testing.T) {
		assert.Nil(t, MustDefaultCustomSettings().HearthRegistryAddress)
	})
	for _, test := range []struct {
		name    string
		address string
		err     string
	}{
		{"other network", otherNet, "invalid 'hearth_registry_address': invalid scheme 'T', expected 'E'"},
		{"broken checksum", brokenChecksum.String(), "invalid WavesAddress checksum"},
		{"not Base58", "0OIl", "failed to unmarshal WavesAddress from JSON"},
		{"empty", "", "incorrect size of an WavesAddress 0"},
		{"short", registry[:10], "incorrect size of an WavesAddress"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := read(`, "hearth_registry_address": "` + test.address + `"`)
			assert.ErrorContains(t, err, test.err)
		})
	}
}
