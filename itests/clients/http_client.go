package clients

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/itests/config"
	d "github.com/wavesplatform/gowaves/itests/docker"
	"github.com/wavesplatform/gowaves/pkg/client"
	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto"
)

type HTTPClient struct {
	impl    Implementation
	ctx     context.Context // The context of the suite, all requests are aborted when it is done.
	cli     *client.Client
	timeout time.Duration
}

func NewHTTPClient(ctx context.Context, t testing.TB, impl Implementation, port string) *HTTPClient {
	c, err := client.NewClient(client.Options{
		BaseUrl: "http://" + config.DefaultIP + ":" + port + "/",
		Client:  &http.Client{Timeout: d.DefaultTimeout},
		ApiKey:  d.DefaultAPIKey,
		ChainID: 'L', // I tried to use constant `utilities.TestChainID`, but after all decided that a little duplication is better in this case.
	})
	require.NoErrorf(t, err, "couldn't create %s node HTTP API client", impl.String())
	return &HTTPClient{
		impl: impl,
		ctx:  ctx,
		cli:  c,
		// actually, there's no need to use such timeout because above we've already set default context for http client
		timeout: 15 * time.Second,
	}
}

func (c *HTTPClient) GetHeight(t testing.TB, opts ...config.WaitOption) *client.BlocksHeight {
	params := config.NewWaitParams(c.ctx, opts...)
	ctx, cancel := context.WithTimeout(params.Ctx, params.Timeout)
	defer cancel()
	h, _, err := c.cli.Blocks.Height(ctx)
	require.NoErrorf(t, err, "failed to get height from %s node", c.impl.String())
	return h
}

func (c *HTTPClient) StateHash(t testing.TB, height uint64, opts ...config.WaitOption) proto.StateHash {
	params := config.NewWaitParams(c.ctx, opts...)
	ctx, cancel := context.WithTimeout(params.Ctx, params.Timeout)
	defer cancel()
	stateHash, _, err := c.cli.Debug.StateHash(ctx, height)
	require.NoErrorf(t, err, "failed to get stateHash from %s node", c.impl.String())
	return stateHash
}

func (c *HTTPClient) PrintMsg(t testing.TB, msg string) {
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout)
	defer cancel()
	_, err := c.cli.Debug.PrintMsg(ctx, msg)
	// The message is only a mark in the log of the node, so the failure is not fatal. Moreover, it is sent from
	// the teardown of a test, which must not be interrupted.
	assert.NoErrorf(t, err, "failed to send Msg to %s node", c.impl.String())
}

func (c *HTTPClient) GetAssetDetails(assetID crypto.Digest) (*client.AssetsDetail, error) {
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout)
	defer cancel()
	details, _, err := c.cli.Assets.Details(ctx, assetID)
	return details, err
}

func (c *HTTPClient) TransactionInfo(t testing.TB, id crypto.Digest) proto.Transaction {
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout)
	defer cancel()
	info, _, err := c.cli.Transactions.Info(ctx, id)
	require.NoErrorf(t, err, "failed to get TransactionInfo from %s node", c.impl.String())
	return info
}

func (c *HTTPClient) TransactionInfoRaw(id crypto.Digest) (proto.Transaction, *client.Response, error) {
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout)
	defer cancel()
	return c.cli.Transactions.Info(ctx, id)
}

func (c *HTTPClient) TransactionBroadcast(transaction proto.Transaction) (*client.Response, error) {
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout)
	defer cancel()
	return c.cli.Transactions.Broadcast(ctx, transaction)
}

func (c *HTTPClient) WavesBalance(t testing.TB, address proto.WavesAddress) *client.AddressesBalance {
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout)
	defer cancel()
	balance, _, err := c.cli.Addresses.Balance(ctx, address)
	require.NoErrorf(t, err, "failed to get waves balance from %s node", c.impl.String())
	return balance
}

func (c *HTTPClient) AssetBalance(
	t testing.TB, address proto.WavesAddress, assetID crypto.Digest,
) *client.AssetsBalanceAndAsset {
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout)
	defer cancel()
	balance, _, err := c.cli.Assets.BalanceByAddressAndAsset(ctx, address, assetID)
	require.NoErrorf(t, err, "failed to get asset balance from %s node", c.impl.String())
	return balance
}

func (c *HTTPClient) ConnectedPeers() ([]*client.PeersConnectedRow, *client.Response, error) {
	return c.ConnectedPeersCtx(c.ctx)
}

func (c *HTTPClient) ConnectedPeersCtx(ctx context.Context) ([]*client.PeersConnectedRow, *client.Response, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	connectedPeers, resp, err := c.cli.Peers.Connected(ctx)
	return connectedPeers, resp, err
}

func (c *HTTPClient) BlockHeader(t testing.TB, height proto.Height) *client.Headers {
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout)
	defer cancel()

	header, _, err := c.cli.Blocks.HeadersAt(ctx, height)
	require.NoErrorf(t, err, "failed to get block header from %s node", c.impl.String())
	return header
}

func (c *HTTPClient) Rewards(t testing.TB) *client.RewardInfo {
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout)
	defer cancel()

	rewardInfo, _, err := c.cli.Blockchain.Rewards(ctx)
	require.NoErrorf(t, err, "failed to get rewards from %s node", c.impl.String())
	return rewardInfo
}

func (c *HTTPClient) RewardsAtHeight(t testing.TB, height proto.Height) *client.RewardInfo {
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout)
	defer cancel()

	rewardInfo, _, err := c.cli.Blockchain.RewardsAtHeight(ctx, height)
	require.NoErrorf(t, err, "failed to get rewards from %s node", c.impl.String())
	return rewardInfo
}

func (c *HTTPClient) RollbackToHeight(t testing.TB, height uint64, returnTxToUtx bool) *proto.BlockID {
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout)
	defer cancel()

	blockID, _, err := c.cli.Debug.RollbackToHeight(ctx, height, returnTxToUtx)
	require.NoErrorf(t, err, "failed to rollback to height on %s node", c.impl.String())
	return blockID
}

func (c *HTTPClient) HeightFinalized(t testing.TB) proto.Height {
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout)
	defer cancel()

	h, _, err := c.cli.Blocks.HeightFinalized(ctx)
	require.NoErrorf(t, err, "failed to get finalized height from %s node", c.impl.String())

	return h
}

func (c *HTTPClient) BlockFinalized(t testing.TB) *proto.BlockHeader {
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout)
	defer cancel()

	header, _, err := c.cli.Blocks.BlockFinalized(ctx)
	require.NoErrorf(t, err, "failed to get finalized header from %s node", c.impl.String())
	require.NotNil(t, header, "finalized header is nil from %s node", c.impl.String())

	return header
}

func (c *HTTPClient) CommitmentGeneratorsAt(t testing.TB, height proto.Height) []client.GeneratorInfoResponse {
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout)
	defer cancel()

	gens, _, err := c.cli.Generators.CommitmentGeneratorsAt(ctx, height)
	require.NoErrorf(t, err, "failed to get generators at height %d from %s node", height, c.impl.String())

	return gens
}

func (c *HTTPClient) SignCommit(
	t testing.TB,
	req *client.SignCommitRequest,
) *proto.CommitToGenerationWithProofs {
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout)
	defer cancel()

	out, _, err := c.cli.Transactions.SignCommit(ctx, req)
	require.NoErrorf(t, err, "failed to sign commit transaction on %s node", c.impl.String())

	require.NotNil(t, out, "empty response from /transactions/sign on %s node", c.impl.String())
	return out
}
