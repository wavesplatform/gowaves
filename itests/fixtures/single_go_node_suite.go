package fixtures

import (
	"context"
	"net"
	"testing"

	"github.com/stoewer/go-strcase"
	"github.com/stretchr/testify/suite"

	"github.com/wavesplatform/gowaves/itests/clients"
	"github.com/wavesplatform/gowaves/itests/config"
	d "github.com/wavesplatform/gowaves/itests/docker"
	"github.com/wavesplatform/gowaves/pkg/proto"
)

type SingleGoNodeSuite struct {
	suite.Suite

	MainCtx context.Context
	Cancel  context.CancelFunc
	Cfg     config.TestConfig
	Docker  *d.Docker
	Client  *clients.NodeUniversalClient

	suiteT *testing.T // T of the whole suite, see TearDownSuite.
}

func (suite *SingleGoNodeSuite) BaseSetup(options ...config.BlockchainOption) {
	suite.suiteT = suite.T()
	var abort context.CancelCauseFunc
	suite.MainCtx, abort, suite.Cancel = newSuiteContext(suite.T())
	suiteName := strcase.KebabCase(suite.T().Name())
	cfg, err := config.NewBlockchainConfig(options...)
	suite.Require().NoError(err, "couldn't create blockchain config")
	suite.Cfg = cfg.TestConfig()

	goConfigurator, err := config.NewGoConfigurator(suiteName, cfg)
	suite.Require().NoError(err, "couldn't create Go configurator")

	docker, err := d.NewDocker(suite.MainCtx, suiteName)
	suite.Require().NoError(err, "couldn't create Docker pool")
	suite.Docker = docker
	// The container and the network are released in any case: the setup or the teardown of the suite can be
	// interrupted by a failure at any point.
	suite.T().Cleanup(func() { docker.Finish(suite.MainCtx, suite.Cancel) })

	sErr := docker.StartGoNode(suite.MainCtx, goConfigurator)
	suite.Require().NoError(sErr, "couldn't start Go node container")
	docker.WatchNodes(suite.MainCtx, abort) // Abort the suite if the node dies.

	gp, err := proto.NewPeerInfoFromString(docker.GoNode().IP() + ":" + config.BindPort)
	suite.Require().NoError(err, "failed to create Go peer info")
	peers := []proto.PeerInfo{gp}
	addr := net.JoinHostPort(config.DefaultIP, docker.GoNode().Ports().BindPort)
	suite.Client = clients.NewNodeUniversalClient(suite.MainCtx, suite.T(), clients.NodeGo,
		docker.GoNode().Ports().RESTAPIPort, docker.GoNode().Ports().GRPCPort, addr, peers)
	suite.Client.Handshake()
}

func (suite *SingleGoNodeSuite) SetupSuite() {
	suite.BaseSetup()
}

// TearDownSuite closes the client. Docker resources are released by the cleanup function registered in the setup.
func (suite *SingleGoNodeSuite) TearDownSuite() {
	if suite.Client == nil {
		return // The setup has failed.
	}
	// The teardown of a test that was interrupted by a failure leaves T of that test in the suite. That T is
	// completed already and any use of it panics, so restore T of the suite.
	suite.SetT(suite.suiteT)
	defer suite.Client.Close(suite.T())
	if cause := abortCause(suite.MainCtx, suite.Docker); cause != nil {
		suite.T().Errorf("Suite was aborted: %v", cause)
	}
}

func (suite *SingleGoNodeSuite) SetupTest() {
	suite.Client.SendStartMessage(suite.T())
}

func (suite *SingleGoNodeSuite) TearDownTest() {
	suite.Client.SendEndMessage(suite.T())
}
