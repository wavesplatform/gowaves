package state

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/consensus"
	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
	"github.com/wavesplatform/gowaves/pkg/util/genesis_generator"
)

const (
	fiTestVotedFeature     = int16(100)
	fiTestActivationHeight = proto.Height(3)
	fiTestGenesisBalance   = 1_000_000 * proto.PriceConstant
	fiTestGenesisBT        = 1_000
)

// chainAccount is an account of fiChain that can generate blocks and sign transactions.
type chainAccount struct {
	sk   crypto.SecretKey
	pk   crypto.PublicKey
	addr proto.WavesAddress
}

func newChainAccount(t *testing.T, seed string) chainAccount {
	sk, pk, err := crypto.GenerateKeyPair([]byte(seed))
	require.NoError(t, err)
	addr, err := proto.NewAddressFromPublicKey(proto.CustomNetScheme, pk)
	require.NoError(t, err)
	return chainAccount{sk: sk, pk: pk, addr: addr}
}

// fiChain is a custom blockchain with real proto blocks. By default, blocks are mined by a single generator.
// It is used to test the block header rules on the whole block appending path.
type fiChain struct {
	t     *testing.T
	sm    *stateManager
	sets  *settings.BlockchainSettings
	miner chainAccount
	pos   consensus.PosCalculator
}

type fiChainOptions struct {
	configure   func(sets *settings.BlockchainSettings) // Changes the default settings if it is not nil.
	balances    map[proto.WavesAddress]uint64           // Genesis balances besides the balance of the default generator.
	stateHashes bool                                    // Build legacy state hashes.
}

// newFIChain creates a chain with the genesis block only, where the given features are activated at the given height.
// The features activated above the genesis block are only approved here, so the chain activates them itself.
func newFIChain(t *testing.T, activationHeight proto.Height, activated ...settings.Feature) *fiChain {
	return newFIChainWithOptions(t, fiChainOptions{}, activationHeight, activated...)
}

func newFIChainWithOptions(
	t *testing.T, opts fiChainOptions, activationHeight proto.Height, activated ...settings.Feature,
) *fiChain {
	miner := newChainAccount(t, "finality improvements header rules test generator")
	sets := settings.MustDefaultCustomSettings()
	sets.MinBlockTime = 15_000
	sets.DelayDelta = 8
	sets.GenerationPeriod = 100
	sets.PreactivatedFeatures = []int16{int16(settings.FairPoS), int16(settings.BlockV5)}
	if activationHeight > 1 {
		sets.FeaturesVotingPeriod = 1 // A feature is activated at the next height after its approval.
		sets.DoubleFeaturesPeriodsAfterHeight = math.MaxUint64
	}
	if opts.configure != nil {
		opts.configure(sets)
	}
	ts := uint64(time.Now().Add(-6 * time.Hour).UnixMilli()) // #nosec G115: positive timestamp.
	genesisTxs := []genesis_generator.GenesisTransactionInfo{
		{Address: miner.addr, Amount: fiTestGenesisBalance, Timestamp: ts},
	}
	for addr, amount := range opts.balances {
		genesisTxs = append(genesisTxs,
			genesis_generator.GenesisTransactionInfo{Address: addr, Amount: amount, Timestamp: ts})
	}
	genesis, err := genesis_generator.GenerateGenesisBlock(sets.AddressSchemeCharacter, genesisTxs, fiTestGenesisBT, ts)
	require.NoError(t, err)
	sets.Genesis = *genesis

	params := DefaultTestingStateParams()
	params.BuildStateHashes = opts.stateHashes
	sm := newTestStateManager(t, true, params, sets)
	f, ok := sm.stor.features.(*features)
	require.True(t, ok, "unexpected features storage type %T", sm.stor.features)
	genesisID, err := sm.HeightToBlockID(1)
	require.NoError(t, err)
	for _, id := range activated {
		if activationHeight > 1 {
			r := &approvedFeaturesRecord{approvalHeight: activationHeight - 1}
			require.NoError(t, f.approveFeature(int16(id), r, genesisID))
			continue
		}
		r := &activatedFeaturesRecord{activationHeight: activationHeight}
		require.NoError(t, f.activateFeature(int16(id), r, genesisID))
	}
	require.NoError(t, sm.flush())
	return &fiChain{
		t:     t,
		sm:    sm,
		sets:  sets,
		miner: miner,
		pos:   consensus.NewFairPosCalculator(sets.DelayDelta, sets.MinBlockTime),
	}
}

func (c *fiChain) height() proto.Height {
	h, err := c.sm.Height()
	require.NoError(c.t, err)
	return h
}

// blockTemplate describes a block of fiChain.
type blockTemplate struct {
	miner        chainAccount
	balance      uint64 // The generating balance that gives the block delay, it is taken from the state if zero.
	votes        []int16
	transactions proto.Transactions
	stateHash    *crypto.Digest
	challenged   *proto.ChallengedHeader
}

// mine creates a valid next block of the default generator with the given feature votes.
func (c *fiChain) mine(votes ...int16) *proto.Block {
	return c.mineBlock(blockTemplate{miner: c.miner, votes: votes})
}

// mineBlock creates the next block with the least timestamp allowed for the generating balance.
func (c *fiChain) mineBlock(bt blockTemplate) *proto.Block {
	refHS, err := c.sm.NewestHitSourceAtHeight(c.pos.HeightForHit(c.height()))
	require.NoError(c.t, err)
	gsp := consensus.VRFGenerationSignatureProvider
	gs, err := gsp.GenerationSignature(bt.miner.sk, refHS)
	require.NoError(c.t, err)
	hs, err := gsp.HitSource(bt.miner.sk, refHS)
	require.NoError(c.t, err)
	b := c.newBlock(bt, proto.ProtobufBlockVersion, gs, hs)
	c.sign(b, bt.miner)
	return b
}

// newBlock creates the next block without a signature from the generation signature and the hit source.
func (c *fiChain) newBlock(bt blockTemplate, version proto.BlockVersion, gs, hs []byte) *proto.Block {
	parentHeight := c.height()
	parent, err := c.sm.BlockByHeight(parentHeight)
	require.NoError(c.t, err)
	hit, err := consensus.GenHit(hs)
	require.NoError(c.t, err)
	balance := bt.balance
	if balance == 0 {
		header := &proto.BlockHeader{GeneratorPublicKey: bt.miner.pk, ChallengedHeader: bt.challenged}
		balance, err = c.sm.NewestMinerGeneratingBalance(header, parentHeight)
		require.NoError(c.t, err)
	}
	delay, err := c.pos.CalculateDelay(hit, parent.BaseTarget, balance)
	require.NoError(c.t, err)
	ts := parent.Timestamp + delay
	var ggpTS uint64
	if parentHeight > 2 {
		ggp, ggpErr := c.sm.HeaderByHeight(parentHeight - 2)
		require.NoError(c.t, ggpErr)
		ggpTS = ggp.Timestamp
	}
	target, err := c.pos.CalculateBaseTarget(c.sets.AverageBlockDelaySeconds, parentHeight, parent.BaseTarget,
		parent.Timestamp, ggpTS, ts)
	require.NoError(c.t, err)
	b, err := proto.CreateBlock(bt.transactions, ts, parent.BlockID(), bt.miner.pk,
		proto.NxtConsensus{BaseTarget: target, GenSignature: gs}, version, bt.votes, -1,
		c.sets.AddressSchemeCharacter, bt.stateHash, nil)
	require.NoError(c.t, err)
	b.ChallengedHeader = bt.challenged
	return b
}

// sign signs the block and updates its ID, it must be called again after a change of the block.
func (c *fiChain) sign(b *proto.Block, miner chainAccount) {
	require.NoError(c.t, b.Sign(c.sets.AddressSchemeCharacter, miner.sk))
	require.NoError(c.t, b.GenerateBlockID(c.sets.AddressSchemeCharacter))
}

func (c *fiChain) apply(b *proto.Block) error {
	_, err := c.sm.AddDeserializedBlock(b)
	return err
}

// TestFinalityImprovementsHeaderRules mirrors Scala `BlockHeaderValidationSpec`: the feature votes of proto blocks
// must be unique and sorted from the activation height of Proven Inference.
func TestFinalityImprovementsHeaderRules(t *testing.T) {
	for _, tc := range []struct {
		name             string
		features         []settings.Feature
		activationHeight proto.Height
	}{
		{name: "no features"},
		{
			name:             "DeterministicFinality alone",
			features:         []settings.Feature{settings.DeterministicFinality},
			activationHeight: fiTestActivationHeight,
		},
		{
			name:             "ProvenInference alone",
			features:         []settings.Feature{settings.ProvenInference},
			activationHeight: fiTestActivationHeight,
		},
	} {
		rulesOn := slices.Contains(tc.features, settings.ProvenInference)
		for _, bad := range []struct {
			name  string
			votes []int16
			err   string
		}{
			{name: "duplicate votes", votes: []int16{fiTestVotedFeature, fiTestVotedFeature},
				err: "duplicates in feature votes"},
			{name: "unsorted votes", votes: []int16{fiTestVotedFeature, fiTestVotedFeature - 1},
				err: "unsorted feature votes"},
		} {
			t.Run(tc.name+"/"+bad.name, func(t *testing.T) {
				c := newFIChain(t, tc.activationHeight, tc.features...)
				// Before the activation height the block is accepted.
				require.NoError(t, c.apply(c.mine(bad.votes...)))
				require.Equal(t, fiTestActivationHeight-1, c.height())
				// At the activation height the rules switch on.
				err := c.apply(c.mine(bad.votes...))
				if rulesOn {
					assert.ErrorContains(t, err, bad.err)
					assert.Equal(t, fiTestActivationHeight-1, c.height())
					// A block with valid votes is accepted.
					require.NoError(t, c.apply(c.mine(fiTestVotedFeature-1, fiTestVotedFeature)))
				} else {
					assert.NoError(t, err)
				}
				assert.Equal(t, fiTestActivationHeight, c.height())
			})
		}
	}
}

// TestFinalityImprovementsHeaderRulesKeepStoredBlocks checks that a block with duplicate feature votes accepted
// before the activation still loads, is served and survives a rollback after the activation.
func TestFinalityImprovementsHeaderRulesKeepStoredBlocks(t *testing.T) {
	c := newFIChain(t, fiTestActivationHeight, settings.ProvenInference)
	// With the window of one block a single vote approves a feature after the activation of feature 27,
	// so the chain activates the features voted for at the activation height.
	markImplemented(t, c.sm.stor.features, settings.Feature(fiTestVotedFeature-1), settings.Feature(fiTestVotedFeature))
	scheme := c.sets.AddressSchemeCharacter
	duplicateVotes := c.mine(fiTestVotedFeature, fiTestVotedFeature)
	require.NoError(t, c.apply(duplicateVotes))
	votes, err := c.sm.VotesNum(fiTestVotedFeature)
	require.NoError(t, err)
	assert.Equal(t, uint64(2), votes, "the duplicate vote is counted twice")
	afterActivation := []*proto.Block{
		c.mine(fiTestVotedFeature-1, fiTestVotedFeature),
	}
	require.NoError(t, c.apply(afterActivation[0]))
	afterActivation = append(afterActivation, c.mine())
	require.NoError(t, c.apply(afterActivation[1]))
	require.Equal(t, fiTestActivationHeight+1, c.height())

	// The stored block loads and is served as it is.
	stored, err := c.sm.BlockByHeight(fiTestActivationHeight - 1)
	require.NoError(t, err)
	assert.Equal(t, duplicateVotes.BlockID(), stored.BlockID())
	assert.Equal(t, []int16{fiTestVotedFeature, fiTestVotedFeature}, stored.Features)
	bts, err := stored.Marshal(scheme)
	require.NoError(t, err)
	served := new(proto.Block)
	require.NoError(t, served.UnmarshalFromProtobuf(bts))
	require.NoError(t, served.GenerateBlockID(scheme))
	assert.Equal(t, duplicateVotes.BlockID(), served.BlockID())
	assert.Equal(t, stored.Features, served.Features)

	// Rollback to the stored block keeps it.
	require.NoError(t, c.sm.RollbackToHeight(fiTestActivationHeight-1, false))
	require.Equal(t, fiTestActivationHeight-1, c.height())
	stored, err = c.sm.BlockByHeight(fiTestActivationHeight - 1)
	require.NoError(t, err)
	assert.Equal(t, duplicateVotes.BlockID(), stored.BlockID())

	// Rollback below the stored block removes it and the discarded blocks can be applied again,
	// as the node does when it fails to switch to a fork.
	require.NoError(t, c.sm.RollbackToHeight(1, false))
	require.Equal(t, proto.Height(1), c.height())
	for _, b := range append([]*proto.Block{duplicateVotes}, afterActivation...) {
		require.NoError(t, c.apply(b))
	}
	assert.Equal(t, fiTestActivationHeight+1, c.height())
	top, err := c.sm.BlockByHeight(fiTestActivationHeight + 1)
	require.NoError(t, err)
	assert.Equal(t, afterActivation[1].BlockID(), top.BlockID())
}

// TestOutdatedBlockVersion checks that a correctly mined block of an old version is rejected after BlockV5.
func TestOutdatedBlockVersion(t *testing.T) {
	c := newFIChain(t, 1)
	for _, version := range []proto.BlockVersion{proto.NgBlockVersion, proto.RewardBlockVersion} {
		b := c.mine()
		b.Version = version
		c.sign(b, c.miner)
		require.ErrorContains(t, c.apply(b), "is less than valid version")
	}
	require.NoError(t, c.apply(c.mine()))
}
