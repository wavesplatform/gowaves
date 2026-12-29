package state_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/wavesplatform/gowaves/pkg/api"
	g "github.com/wavesplatform/gowaves/pkg/grpc/generated/waves/node/grpc"
	"github.com/wavesplatform/gowaves/pkg/grpc/server"
	"github.com/wavesplatform/gowaves/pkg/libs/microblock_cache"
	"github.com/wavesplatform/gowaves/pkg/libs/ntptime"
	"github.com/wavesplatform/gowaves/pkg/miner"
	"github.com/wavesplatform/gowaves/pkg/miner/endorsementpool"
	"github.com/wavesplatform/gowaves/pkg/miner/scheduler"
	"github.com/wavesplatform/gowaves/pkg/miner/utxpool"
	"github.com/wavesplatform/gowaves/pkg/node/blocks_applier"
	"github.com/wavesplatform/gowaves/pkg/node/fsm"
	"github.com/wavesplatform/gowaves/pkg/node/messages"
	"github.com/wavesplatform/gowaves/pkg/node/network"
	"github.com/wavesplatform/gowaves/pkg/node/peers"
	"github.com/wavesplatform/gowaves/pkg/p2p/peer"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/services"
	"github.com/wavesplatform/gowaves/pkg/state"
	"github.com/wavesplatform/gowaves/pkg/wallet"
)

type noScheduler struct{}

func (noScheduler) Reschedule() {}

type miningAllowed struct{}

func (miningAllowed) IsMiningAllowed() bool { return true }

// newWorkBoostNode creates the state machine of a full node that works with the state of the chain.
func newWorkBoostNode(t *testing.T, c *state.WorkBoostChain) *fsm.FSM {
	const (
		microblockInterval = 5 * time.Second
		obsolescence       = 24 * time.Hour
		utxSize            = 1000
	)
	pm := peers.NewMockPeerManager(t)
	pm.EXPECT().EachConnected(mock.Anything).Maybe()
	endorsements, err := endorsementpool.NewEndorsementPool(c.Settings().MaxEndorsements)
	require.NoError(t, err)
	logger := slog.New(slog.DiscardHandler)
	node, _, err := fsm.NewFSM(services.Services{
		State:           c.State(),
		Peers:           pm,
		Scheduler:       noScheduler{},
		BlocksApplier:   blocks_applier.NewBlocksApplier(),
		UtxPool:         utxpool.New(utxSize, utxpool.NoOpValidator{}, c.Settings()),
		EndorsementPool: endorsements,
		Scheme:          c.Settings().AddressSchemeCharacter,
		Time:            ntptime.Stub{},
		MicroBlockCache: microblock_cache.NewMicroBlockCache(),
		SkipMessageList: &messages.SkipMessageList{},
	}, microblockInterval, obsolescence, new(network.SyncPeer), false, logger, logger, c.Settings().GenerationPeriod)
	require.NoError(t, err)
	return node
}

// TestWorkBoostLetsGenerateBelowMinimalBalance ports the test "lets a committed generator below the minimum balance
// mine only with the boost" of Scala WorkBoostTest. The blocks go through the state machine of the node, as they do
// when they are received from the network. The work is recorded by a microblock of the last block of the first period.
func TestWorkBoostLetsGenerateBelowMinimalBalance(t *testing.T) {
	const insufficientBalance = "generator's generating balance is less than required for generation"
	for _, tc := range []struct {
		name        string
		withWork    bool // The node has applied the microblock with the work.
		includeWork bool // The key block refers to this microblock.
		err         string
	}{
		{name: "no work", err: insufficientBalance},
		{name: "work in the referenced microblock", withWork: true, includeWork: true},
		{name: "work in the microblock after the referenced block", withWork: true, err: insufficientBalance},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := state.NewWorkBoostChain(t)
			node := newWorkBoostNode(t, c)
			p := peer.NewMockPeer(t)
			p.EXPECT().Handshake().Return(proto.Handshake{NodeName: "test"}).Maybe()

			c.AdvanceTo(state.WorkBoostPeriodEnd - 1)
			beforeWork := c.MineBlock(c.Miner, 0)
			_, err := node.MinedBlock(beforeWork, proto.MiningLimits{}, c.Miner, nil)
			require.NoError(t, err)
			balance := c.BalanceWithoutBoost()
			require.Less(t, balance, state.WorkBoostMinimalBalance)
			require.Greater(t, 3*balance, state.WorkBoostMinimalBalance)

			// The key block of the generator has the timestamp that is valid for the boosted balance in all the cases.
			reference, keyBlock := beforeWork.BlockID(), c.MineBlock(c.Generator, 3*balance)
			if tc.withWork {
				micro := c.MineMicroBlock(beforeWork, c.Work())
				_, err = node.MicroBlock(p, micro)
				require.NoError(t, err)
				require.Equal(t, micro.TotalBlockID, c.State().TopBlock().BlockID())
				if tc.includeWork {
					reference, keyBlock = micro.TotalBlockID, c.MineBlock(c.Generator, 3*balance)
				}
			}
			require.Equal(t, reference, keyBlock.Parent)

			_, err = node.Block(p, keyBlock)
			expectedTop, expectedHeight := keyBlock.BlockID(), state.WorkBoostPeriodEnd+1
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
				expectedTop, expectedHeight = reference, state.WorkBoostPeriodEnd
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, expectedTop, c.State().TopBlock().BlockID())
			height, err := c.State().Height()
			require.NoError(t, err)
			assert.Equal(t, expectedHeight, height)
		})
	}
}

// TestWorkBoostInScheduler checks that the miner uses the boosted balance for the delay of its block and that the state
// accepts the block made at this time.
func TestWorkBoostInScheduler(t *testing.T) {
	c := state.NewWorkBoostChain(t)
	c.Apply(c.MineBlock(c.Miner, 0, c.Work()))
	c.AdvanceTo(state.WorkBoostPeriodEnd)
	balance := c.BalanceWithoutBoost()
	boosted := c.MineBlock(c.Generator, 3*balance).Timestamp
	require.Less(t, boosted, c.MineBlock(c.Generator, balance).Timestamp)

	w := wallet.NewWallet()
	require.NoError(t, w.AddAccountSeed([]byte("generator")))
	sch, err := scheduler.NewScheduler(c.State(), w, c.Settings(), ntptime.Stub{}, miningAllowed{}, 24*time.Hour, true)
	require.NoError(t, err)
	sch.Reschedule()
	emits := sch.Emits()
	require.Len(t, emits, 1)
	emit := emits[0]
	require.Equal(t, c.Generator.Public, emit.KeyPair.Public)
	assert.Equal(t, boosted, emit.Timestamp)

	m := miner.NewMicroblockMiner(services.Services{
		State: c.State(), Scheme: c.Settings().AddressSchemeCharacter,
	}, nil, -1)
	block, _, err := m.MineKeyBlock(t.Context(), emit.Timestamp, emit.KeyPair, emit.Parent, emit.BaseTarget,
		emit.GenSignature, emit.VRF)
	require.NoError(t, err)
	height, err := blocks_applier.NewBlocksApplier().Apply(c.State(), []*proto.Block{block})
	require.NoError(t, err)
	assert.Equal(t, state.WorkBoostPeriodEnd+1, height)
	assert.Equal(t, block.BlockID(), c.State().TopBlock().BlockID())
}

// balancesStream keeps the responses of the gRPC method GetBalances.
type balancesStream struct {
	grpc.ServerStream

	responses []*g.BalanceResponse
}

func (s *balancesStream) Send(r *g.BalanceResponse) error {
	s.responses = append(s.responses, r)
	return nil
}

// TestWorkBoostInAPI checks the endpoints that return the generating balance: the balances of an account in the gRPC
// API and the generators at a height in the REST API. Other REST endpoints don't return it.
func TestWorkBoostInAPI(t *testing.T) {
	for _, tc := range []struct {
		name  string
		boost uint64
		work  func(c *state.WorkBoostChain) []proto.Transaction
	}{
		{"with work", 3, func(c *state.WorkBoostChain) []proto.Transaction { return []proto.Transaction{c.Work()} }},
		{"without work", 1, func(*state.WorkBoostChain) []proto.Transaction { return nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := state.NewWorkBoostChain(t)
			c.Apply(c.MineBlock(c.Miner, 0, tc.work(c)...))
			c.AdvanceTo(state.WorkBoostPeriodEnd)
			balance := c.BalanceWithoutBoost()
			addr, err := c.Generator.Addr(c.Settings().AddressSchemeCharacter)
			require.NoError(t, err)

			srv, err := server.NewServer(services.Services{
				State: c.State(), Scheme: c.Settings().AddressSchemeCharacter,
			})
			require.NoError(t, err)
			stream := new(balancesStream)
			require.NoError(t, srv.GetBalances(&g.BalancesRequest{Address: addr.Bytes()}, stream))
			require.Len(t, stream.responses, 1)
			waves := stream.responses[0].GetWaves()
			assert.EqualValues(t, tc.boost*balance, waves.Generating)
			assert.EqualValues(t, balance, waves.Effective, "only the generating balance is boosted")

			c.AdvanceTo(state.WorkBoostPeriodEnd + 1)
			expected := uint64(0) // The balance less than the minimal one is replaced by zero in the generator set.
			if tc.boost*balance >= state.WorkBoostMinimalBalance {
				expected = tc.boost * balance
			}
			var generators []struct {
				Address string `json:"address"`
				Balance uint64 `json:"balance"`
			}
			getGeneratorsAt(t, c.State(), state.WorkBoostPeriodEnd+1, &generators)
			require.Len(t, generators, 2)
			assert.Equal(t, addr.String(), generators[1].Address)
			assert.Equal(t, expected, generators[1].Balance)
		})
	}
}

func getGeneratorsAt(t *testing.T, st state.State, height proto.Height, out any) {
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("height", fmt.Sprint(height))
	ctx := context.WithValue(t.Context(), chi.RouteCtxKey, routeCtx)
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("/generators/at/%d", height), nil)
	resp := httptest.NewRecorder()
	require.NoError(t, api.NewNodeAPI(nil, st).GeneratorsAt(resp, req))
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), out))
}
