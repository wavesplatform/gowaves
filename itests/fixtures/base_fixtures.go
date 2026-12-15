package fixtures

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"

	"github.com/stoewer/go-strcase"

	"github.com/wavesplatform/gowaves/itests/clients"
	"github.com/wavesplatform/gowaves/itests/config"
	d "github.com/wavesplatform/gowaves/itests/docker"
)

type BaseSuite struct {
	suite.Suite

	MainCtx     context.Context
	Cancel      context.CancelFunc
	Cfg         config.TestConfig
	Docker      *d.Docker
	Clients     *clients.NodesClients
	SendToNodes []clients.Implementation

	suiteT *testing.T // T of the whole suite, see TearDownSuite.
}

func (suite *BaseSuite) BaseSetup(options ...config.BlockchainOption) {
	suite.BaseSetupWithImages(config.ScalaImageRepository, config.ScalaImageTag, options...)
}

func (suite *BaseSuite) BaseSetupWithImages(scalaRepository, scalaTag string,
	options ...config.BlockchainOption) {
	suite.suiteT = suite.T()
	var abort context.CancelCauseFunc
	suite.MainCtx, abort, suite.Cancel = newSuiteContext(suite.T())
	suiteName := strcase.KebabCase(suite.T().Name())
	cfg, err := config.NewBlockchainConfig(options...)
	suite.Require().NoError(err, "couldn't create blockchain config")
	suite.Cfg = cfg.TestConfig()

	goConfigurator, err := config.NewGoConfigurator(suiteName, cfg)
	suite.Require().NoError(err, "couldn't create Go configurator")

	scalaConfigurator, err := config.NewScalaConfigurator(suiteName, cfg)
	suite.Require().NoError(err, "couldn't create Scala configurator")
	scalaConfigurator.WithGoNode("go-node").WithImageRepository(scalaRepository).WithImageTag(scalaTag)

	docker, err := d.NewDocker(suite.MainCtx, suiteName)
	suite.Require().NoError(err, "couldn't create Docker pool")
	suite.Docker = docker
	// Containers and the network are released in any case: the setup or the teardown of the suite can be
	// interrupted by a failure at any point.
	suite.T().Cleanup(func() {
		slog.Info("Closing Docker")
		docker.Finish(suite.MainCtx, suite.Cancel)
	})

	sErr := docker.StartNodes(suite.MainCtx, goConfigurator, scalaConfigurator)
	suite.Require().NoError(sErr, "couldn't start nodes")
	docker.WatchNodes(suite.MainCtx, abort) // Abort the suite if a node dies.

	suite.Clients = clients.NewNodesClients(suite.MainCtx, suite.T(), docker.GoNode().IP(), docker.ScalaNode().IP(),
		docker.GoNode().Ports(), docker.ScalaNode().Ports())
	suite.Clients.Handshake()
	suite.SendToNodes = []clients.Implementation{clients.NodeGo}
}

func (suite *BaseSuite) SetupSuite() {
	suite.BaseSetup()
}

// TearDownSuite compares the state hashes of the nodes and closes the clients. Docker resources are released by
// the cleanup function registered in the setup.
func (suite *BaseSuite) TearDownSuite() {
	if suite.Clients == nil {
		return // The setup has failed.
	}
	// The teardown of a test that was interrupted by a failure leaves T of that test in the suite. That T is
	// completed already and any use of it panics, so restore T of the suite.
	suite.SetT(suite.suiteT)
	defer func() {
		slog.Info("Closing clients")
		suite.Clients.Close(suite.T())
	}()
	if cause := abortCause(suite.MainCtx, suite.Docker); cause != nil {
		// The nodes are not available, do not wait for them.
		suite.T().Errorf("Suite was aborted, state hashes are not compared: %v", cause)
		return
	}
	suite.Clients.WaitForStateHashEquality(suite.T())
}

func (suite *BaseSuite) SetupTest() {
	const waitForConnectedPeersTimeout = 5 * time.Second
	err := suite.Clients.WaitForConnectedPeers(suite.MainCtx, waitForConnectedPeersTimeout)
	suite.Require().NoError(err, "no connected peers or an unexpected error occurred")
	suite.Clients.WaitForHeight(suite.T(), 2) // Wait for nodes to start mining
	suite.Clients.SendStartMessage(suite.T())
}

func (suite *BaseSuite) TearDownTest() {
	suite.Clients.SendEndMessage(suite.T())
}

type BaseNegativeSuite struct {
	BaseSuite
}

func (suite *BaseNegativeSuite) SetupSuite() {
	suite.BaseSetup()
	suite.SendToNodes = append(suite.SendToNodes, clients.NodeScala)
}
