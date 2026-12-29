package itests

import (
	"testing"
	"time"

	"github.com/ccoveille/go-safecast/v2"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/itests/clients"
	"github.com/wavesplatform/gowaves/itests/config"
	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/bls"
	g "github.com/wavesplatform/gowaves/pkg/grpc/generated/waves/node/grpc"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

// provenInferenceActiveAtNextHeight reports whether the node has feature 27 "Proven Inference" activated at the
// current height, which then holds for the next block too. The feature switches on the Finality Improvements rules.
// A commitment sent now goes to the next block, so the rules at that height select the form of its proof of
// possession, as Scala's `TransactionsApiRoute.popSenderBound` does.
// The gRPC activation status is given at the current height only and has no activation height for an approved
// feature, so a feature that activates exactly at the next height is reported as inactive. A commitment sent right
// before the activation height gets the old form and is rejected; tests should not send commitments at that height.
func provenInferenceActiveAtNextHeight(t *testing.T, c *clients.NodeUniversalClient) bool {
	h := c.HTTPClient.GetHeight(t).Height
	status := c.GRPCClient.GetFeatureActivationStatusInfo(t, safecast.MustConvert[int32](h))
	for _, fs := range status.GetFeatures() {
		if settings.Feature(fs.GetId()) != settings.ProvenInference {
			continue
		}
		if fs.GetBlockchainStatus() == g.FeatureActivationStatus_ACTIVATED {
			return true
		}
	}
	return false
}

// newCommitmentTransaction creates and signs a CommitToGenerationWithProofs transaction of the account for the
// generation period start. The proof of possession is bound to the sender if senderBound is true,
// see bls.BuildPoPMessage.
func newCommitmentTransaction(
	t testing.TB, scheme proto.Scheme, acc config.AccountInfo, start uint32, senderBound bool,
) *proto.CommitToGenerationWithProofs {
	const ver = 1
	ts, err := safecast.Convert[uint64](time.Now().UnixMilli())
	require.NoError(t, err)

	var popSender *crypto.PublicKey
	if senderBound {
		popSender = &acc.PublicKey
	}
	_, cs, err := bls.ProvePoP(acc.BLSSecretKey, acc.BLSPublicKey, start, popSender)
	require.NoError(t, err)
	ok, err := bls.VerifyPoP(acc.BLSPublicKey, start, popSender, cs)
	require.NoError(t, err)
	require.True(t, ok)
	f, err := safecast.Convert[uint64](fee)
	require.NoError(t, err)
	tx := proto.NewUnsignedCommitToGenerationWithProofs(ver, acc.PublicKey, start, acc.BLSPublicKey, cs, f, ts)
	require.NoError(t, tx.Sign(scheme, acc.SecretKey))
	return tx
}
