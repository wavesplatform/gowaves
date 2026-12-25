package state

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/bls"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

// The indexes of the committed generators of cvChain.
const (
	cvChallenger = uint32(iota)
	cvChallenged
	cvEndorser
	cvSecondEndorser
)

// cvChain is a chain, the next block of which starts a generation period with committed generators, so it can have
// a finalization voting, and can challenge another block.
type cvChain struct {
	*fiChain
	generators []wkAccount
	blsKeys    []bls.SecretKey
	parentID   proto.BlockID
}

func newCVChain(t *testing.T) *cvChain {
	const start = uint32(wbChainPeriodEnd + 1)
	c := new(cvChain)
	balances := make(map[proto.WavesAddress]uint64)
	for _, name := range []string{"challenger", "challenged", "endorser", "second endorser"} {
		a := newStrongAccount(t, name)
		sk, err := bls.GenerateSecretKey([]byte("seed of the BLS key of the " + name))
		require.NoError(t, err)
		c.generators = append(c.generators, a)
		c.blsKeys = append(c.blsKeys, sk)
		balances[a.addr] = wkGeneratorBalance
	}
	c.fiChain = newFIChainWithOptions(t, fiChainOptions{
		configure: func(sets *settings.BlockchainSettings) {
			sets.GenerationPeriod = workBoostTestPeriod
			sets.LightNodeBlockFieldsAbsenceInterval = wbChainPeriodEnd
		},
		balances: balances,
	}, 1, settings.LightNode, settings.DeterministicFinality)

	genesis, err := c.sm.HeaderByHeight(1)
	require.NoError(t, err)
	var commitments proto.Transactions
	for i, a := range c.generators {
		pk, pkErr := c.blsKeys[i].PublicKey()
		require.NoError(t, pkErr)
		_, pop, popErr := bls.ProvePoP(c.blsKeys[i], pk, start, nil)
		require.NoError(t, popErr)
		tx := proto.NewUnsignedCommitToGenerationWithProofs(1, a.pk, start, pk, pop, proto.PriceConstant/10,
			genesis.Timestamp)
		require.NoError(t, tx.Sign(proto.CustomNetScheme, a.sk))
		commitments = append(commitments, tx)
	}
	require.NoError(t, c.apply(c.mineBlock(blockTemplate{miner: c.miner, transactions: commitments})))
	for c.height() < wbChainPeriodEnd {
		require.NoError(t, c.apply(c.mine()))
	}
	c.parentID, err = c.sm.HeightToBlockID(c.height())
	require.NoError(t, err)
	return c
}

func (c *cvChain) blockID(height proto.Height) proto.BlockID {
	id, err := c.sm.HeightToBlockID(height)
	require.NoError(c.t, err)
	return id
}

// voting makes a voting with the endorsements of the parent block by the given generators.
func (c *cvChain) voting(endorsers ...uint32) *proto.FinalizationVoting {
	const finalizedHeight = 1
	msg, err := proto.NewEndorsementCryptoMessage(c.blockID(finalizedHeight), c.parentID, finalizedHeight).Bytes()
	require.NoError(c.t, err)
	v := &proto.FinalizationVoting{
		EndorserIndexes:      endorsers,
		FinalizedBlockHeight: finalizedHeight,
		ConflictEndorsements: []proto.BlockEndorsement{}, // The same as after unmarshalling.
	}
	if len(endorsers) == 0 {
		return v
	}
	signatures := make([]bls.Signature, len(endorsers))
	for i, e := range endorsers {
		signatures[i], err = bls.Sign(c.blsKeys[e], msg)
		require.NoError(c.t, err)
	}
	aggregated, err := bls.AggregateSignatures(signatures)
	require.NoError(c.t, err)
	v.AggregatedEndorsementSignature = &aggregated
	return v
}

// withConflict adds an endorsement of the given generator with the given block at height 1.
func (c *cvChain) withConflict(
	v *proto.FinalizationVoting, endorser uint32, finalizedID proto.BlockID,
) *proto.FinalizationVoting {
	e := proto.BlockEndorsement{
		EndorserIndex:        endorser,
		FinalizedBlockID:     finalizedID,
		FinalizedBlockHeight: 1,
		EndorsedBlockID:      c.parentID,
	}
	msg, err := e.CryptoMessage().Bytes()
	require.NoError(c.t, err)
	e.Signature, err = bls.Sign(c.blsKeys[endorser], msg)
	require.NoError(c.t, err)
	v.ConflictEndorsements = append(v.ConflictEndorsements, e)
	return v
}

// challenge makes a block that challenges a block with the given voting.
func (c *cvChain) challenge(change func(original *proto.Block)) *proto.Block {
	a := c.generators[cvChallenger]
	challenger := chainAccount{sk: a.sk, pk: a.pk, addr: a.addr}
	return newChallengingBlock(c.t, c.fiChain, challenger, c.generators[cvChallenged], nil, change)
}

// TestChallengedBlockWithFinalizationVoting checks that a block, the original block of which has a finalization
// voting, is accepted if the voting is valid, and that the voting itself bans nobody and finalizes nothing.
func TestChallengedBlockWithFinalizationVoting(t *testing.T) {
	foreignID := proto.NewBlockIDFromDigest(crypto.MustFastHash([]byte("block of another chain")))
	for _, tc := range []struct {
		name   string
		voting func(c *cvChain) *proto.FinalizationVoting
		err    string
	}{
		{"no voting", func(*cvChain) *proto.FinalizationVoting { return nil }, ""},
		{"endorsements", func(c *cvChain) *proto.FinalizationVoting {
			return c.voting(cvChallenger, cvEndorser, cvSecondEndorser)
		}, ""},
		{"conflict", func(c *cvChain) *proto.FinalizationVoting {
			return c.withConflict(c.voting(cvChallenger, cvEndorser), cvSecondEndorser, foreignID)
		}, ""},
		{"empty voting", func(*cvChain) *proto.FinalizationVoting {
			return new(proto.FinalizationVoting)
		}, "has empty finalization voting"},
		{"duplicate endorsers", func(c *cvChain) *proto.FinalizationVoting {
			v := c.voting(cvEndorser)
			v.EndorserIndexes = []uint32{cvEndorser, cvEndorser}
			return v
		}, "duplicate endorser index"},
		{"voting for parent", func(c *cvChain) *proto.FinalizationVoting {
			v := c.voting(cvEndorser)
			v.FinalizedBlockHeight = wbChainPeriodEnd
			return v
		}, "should be less than parent block height"},
		{"signature of another generator", func(c *cvChain) *proto.FinalizationVoting {
			v := c.voting(cvEndorser)
			v.EndorserIndexes = []uint32{cvSecondEndorser}
			return v
		}, "invalid aggregated signature"},
		{"unknown endorser", func(c *cvChain) *proto.FinalizationVoting {
			v := c.voting(cvEndorser)
			v.EndorserIndexes = []uint32{uint32(len(c.generators))} // #nosec G115: a few generators.
			return v
		}, "out of bounds"},
		{"endorsement of generator of challenged block", func(c *cvChain) *proto.FinalizationVoting {
			return c.voting(cvChallenged)
		}, "block generator with index 1 found"},
		{"conflict of generator of challenged block", func(c *cvChain) *proto.FinalizationVoting {
			return c.withConflict(c.voting(), cvChallenged, foreignID)
		}, "is made by block generator"},
		{"conflict with canonical block", func(c *cvChain) *proto.FinalizationVoting {
			return c.withConflict(c.voting(), cvEndorser, c.blockID(1))
		}, "does not conflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCVChain(t)
			voting := tc.voting(c)
			b := c.challenge(func(original *proto.Block) { original.FinalizationVoting = voting })
			if tc.err != "" {
				require.ErrorContains(t, c.apply(b), tc.err)
				require.Equal(t, wbChainPeriodEnd, c.height())
				return
			}
			require.NoError(t, c.apply(b))
			height := wbChainPeriodEnd + 1
			require.Equal(t, height, c.height())
			stored, err := c.sm.HeaderByHeight(height)
			require.NoError(t, err)
			require.NotNil(t, stored.ChallengedHeader)
			assert.Equal(t, voting, stored.ChallengedHeader.FinalizationVoting)

			gs, err := c.sm.stor.generators.generators(height)
			require.NoError(t, err)
			assert.False(t, slices.ContainsFunc(gs.Generators, func(g generator) bool { return g.BanHeight != 0 }))
			_, err = c.sm.stor.finality.newestRecord()
			assert.ErrorIs(t, err, ErrNoFinalizationHistory)
		})
	}
}

// TestChallengedBlockWithoutStateHash checks that a block without a state hash can be challenged: a block at this
// height must have one, so the Scala node challenges a block without it as a block with an invalid state hash.
func TestChallengedBlockWithoutStateHash(t *testing.T) {
	c := newCVChain(t)
	require.NoError(t, c.apply(c.challenge(func(original *proto.Block) { original.StateHash = nil })))
	require.Equal(t, wbChainPeriodEnd+1, c.height())
	stored, err := c.sm.HeaderByHeight(c.height())
	require.NoError(t, err)
	require.NotNil(t, stored.ChallengedHeader)
	assert.Nil(t, stored.ChallengedHeader.StateHash)
}
