package state

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto/bls"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

const (
	// WorkBoostPeriodEnd is the last height of the first generation period of WorkBoostChain.
	WorkBoostPeriodEnd = wbChainPeriodEnd
	// WorkBoostMinimalBalance is the minimal generating balance on WorkBoostChain.
	WorkBoostMinimalBalance = 10_000 * wbChainWaves
)

// WorkBoostChain gives a blockchain with Work Boost to the external tests. The packages that use the state
// can't be imported by its internal tests, and only the internal tests can activate a feature at a given height.
//
// Two generators are committed to the second generation period: the default one and the one that has less than
// the minimal generating balance after its commitment. The chain is created with two blocks.
type WorkBoostChain struct {
	Generator proto.KeyPair // Can generate blocks of the second period only with the boost.
	Miner     proto.KeyPair // The default generator, it has enough balance without the boost.

	chain    *fiChain
	registry chainAccount
	state    State
}

func NewWorkBoostChain(t *testing.T) *WorkBoostChain {
	const (
		initial = 15_000 * wbChainWaves
		spent   = 10_000 * wbChainWaves
	)
	registry := newChainAccount(t, "registry")
	generator := proto.MustKeyPair([]byte("generator"))
	generatorAddr, err := generator.Addr(proto.CustomNetScheme)
	require.NoError(t, err)
	chain := newFIChainWithOptions(t, fiChainOptions{
		configure: func(sets *settings.BlockchainSettings) {
			sets.GenerationPeriod = workBoostTestPeriod
			sets.HearthRegistryAddress = &registry.addr
			sets.PreactivatedFeatures = append(sets.PreactivatedFeatures, int16(settings.DataTransaction),
				int16(settings.SmartAccounts))
		},
		balances: map[proto.WavesAddress]uint64{registry.addr: 10 * wbChainWaves, generatorAddr: initial},
	}, 1, settings.DeterministicFinality, settings.ProvenInference)
	c := &WorkBoostChain{
		Generator: generator,
		Miner:     proto.KeyPair{Secret: chain.miner.sk, Public: chain.miner.pk},
		chain:     chain,
		registry:  registry,
		state:     NewThreadSafeState(chain.sm),
	}
	waves := proto.NewOptionalAssetWaves()
	transfer := proto.NewUnsignedTransferWithProofs(2, generator.Public, waves, waves, c.timestamp(), spent,
		proto.PriceConstant/100, proto.NewRecipientFromAddress(chain.miner.addr), nil)
	require.NoError(t, transfer.Sign(chain.sets.AddressSchemeCharacter, generator.Secret))
	c.Apply(c.MineBlock(c.Miner, 0, c.commit(c.Miner), c.commit(generator), transfer))
	return c
}

func (c *WorkBoostChain) State() State {
	return c.state
}

func (c *WorkBoostChain) Settings() *settings.BlockchainSettings {
	return c.chain.sets
}

func (c *WorkBoostChain) timestamp() uint64 {
	top, err := c.chain.sm.HeaderByHeight(c.chain.height())
	require.NoError(c.chain.t, err)
	return top.Timestamp
}

func (c *WorkBoostChain) commit(generator proto.KeyPair) proto.Transaction {
	const start = uint32(wbChainPeriodEnd + 1)
	sk, err := bls.GenerateSecretKey(append([]byte("BLS key of "), generator.Public.Bytes()...))
	require.NoError(c.chain.t, err)
	pk, err := sk.PublicKey()
	require.NoError(c.chain.t, err)
	_, pop, err := bls.ProvePoP(sk, pk, start, &generator.Public) // Bound to the sender by feature 27.
	require.NoError(c.chain.t, err)
	tx := proto.NewUnsignedCommitToGenerationWithProofs(1, generator.Public, start, pk, pop, proto.PriceConstant/10,
		c.timestamp())
	require.NoError(c.chain.t, tx.Sign(c.chain.sets.AddressSchemeCharacter, generator.Secret))
	return tx
}

// Work returns the transaction of the registry that records all the work of the first period for the Generator.
func (c *WorkBoostChain) Work() proto.Transaction {
	addr, err := c.Generator.Addr(c.chain.sets.AddressSchemeCharacter)
	require.NoError(c.chain.t, err)
	tx := proto.NewUnsignedDataWithProofs(2, c.registry.pk, proto.PriceConstant/100, c.timestamp())
	tx.Entries = proto.DataEntries{
		&proto.IntegerDataEntry{Key: "work:1:" + addr.String(), Value: 1},
		&proto.IntegerDataEntry{Key: "work:total:1", Value: 1},
	}
	require.NoError(c.chain.t, tx.Sign(c.chain.sets.AddressSchemeCharacter, c.registry.sk))
	return tx
}

// MineBlock makes a block on top of the state. Its timestamp is the least one allowed for the given generating balance.
// The balance is taken from the state if it is zero.
func (c *WorkBoostChain) MineBlock(generator proto.KeyPair, balance uint64, txs ...proto.Transaction) *proto.Block {
	return c.chain.mineBlock(blockTemplate{
		miner:        chainAccount{sk: generator.Secret, pk: generator.Public},
		balance:      balance,
		transactions: txs,
	})
}

// MineMicroBlock makes a microblock of the Miner that adds the transactions to its block.
func (c *WorkBoostChain) MineMicroBlock(block *proto.Block, txs ...proto.Transaction) *proto.MicroBlock {
	scheme := c.chain.sets.AddressSchemeCharacter
	extended, err := proto.CreateBlock(block.Transactions.Join(txs), block.Timestamp, block.Parent,
		block.GeneratorPublicKey, block.NxtConsensus, block.Version, block.Features, block.RewardVote, scheme, nil, nil)
	require.NoError(c.chain.t, err)
	c.chain.sign(extended, c.chain.miner)
	micro := &proto.MicroBlock{
		VersionField:          block.Version,
		Reference:             block.BlockID(),
		TotalResBlockSigField: extended.BlockSignature,
		TotalBlockID:          extended.BlockID(),
		TransactionCount:      uint32(len(txs)), // #nosec G115: a few transactions.
		Transactions:          txs,
		SenderPK:              c.Miner.Public,
	}
	require.NoError(c.chain.t, micro.Sign(scheme, c.Miner.Secret))
	return micro
}

func (c *WorkBoostChain) Apply(block *proto.Block) {
	require.NoError(c.chain.t, c.chain.apply(block))
}

func (c *WorkBoostChain) AdvanceTo(height proto.Height) {
	for c.chain.height() < height {
		c.Apply(c.MineBlock(c.Miner, 0))
	}
}

// BalanceWithoutBoost returns the generating balance of the Generator at the top height before the boost.
func (c *WorkBoostChain) BalanceWithoutBoost() uint64 {
	addr, err := c.Generator.Addr(c.chain.sets.AddressSchemeCharacter)
	require.NoError(c.chain.t, err)
	b, err := c.chain.sm.stor.balances.newestGeneratingBalanceWithoutBoost(addr.ID(), c.chain.height())
	require.NoError(c.chain.t, err)
	return b
}
