package fsm

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/pkg/errors"
	"github.com/qmuntal/stateless"

	"github.com/ccoveille/go-safecast/v2"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/errs"

	"github.com/wavesplatform/gowaves/pkg/crypto/bls"
	"github.com/wavesplatform/gowaves/pkg/logging"
	"github.com/wavesplatform/gowaves/pkg/metrics"
	"github.com/wavesplatform/gowaves/pkg/miner"
	"github.com/wavesplatform/gowaves/pkg/node/fsm/tasks"
	"github.com/wavesplatform/gowaves/pkg/p2p/peer"
	"github.com/wavesplatform/gowaves/pkg/p2p/peer/extension"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
	"github.com/wavesplatform/gowaves/pkg/state"
)

var errNoFinalization = errors.New("no finalization available")
var errNoEndorsements = errors.New("no endorsements")

// endorsementID hashes the endorsement payload to generate a stable identifier.
func endorsementID(e *proto.BlockEndorsement) (crypto.Digest, error) {
	data, err := e.Marshal()
	if err != nil {
		return crypto.Digest{}, err
	}
	return crypto.FastHash(data)
}

type NGState struct {
	baseInfo    BaseInfo
	blocksCache blockStatesCache
}

func newNGState(baseInfo BaseInfo) State {
	baseInfo.syncPeer.Clear()
	return &NGState{
		baseInfo:    baseInfo,
		blocksCache: newBlockStatesCache(baseInfo.logger, NGStateName),
	}
}

func newNGStateWithCache(baseInfo BaseInfo, cache blockStatesCache) State {
	baseInfo.syncPeer.Clear()
	return &NGState{
		baseInfo:    baseInfo,
		blocksCache: cache,
	}
}

func (a *NGState) Errorf(err error) error {
	return fsmErrorf(a, err)
}

func (a *NGState) String() string {
	return NGStateName
}

func (a *NGState) Transaction(p peer.Peer, t proto.Transaction) (State, Async, error) {
	return tryBroadcastTransaction(a, a.baseInfo, p, t)
}

func (a *NGState) StopMining() (State, Async, error) {
	return newIdleState(a.baseInfo), nil, nil
}

func (a *NGState) Task(task tasks.AsyncTask) (State, Async, error) {
	switch task.TaskType {
	case tasks.Ping:
		return a, nil, nil
	case tasks.AskPeers:
		a.baseInfo.logger.Debug("Requesting peers", "state", a.String())
		a.baseInfo.peers.AskPeers()
		return a, nil, nil
	case tasks.MineMicro:
		t, ok := task.Data.(tasks.MineMicroTaskData)
		if !ok {
			return a, nil, a.Errorf(errors.Errorf(
				"unexpected type %T, expected 'tasks.MineMicroTaskData'", task.Data))
		}
		return a.mineMicro(t.Block, t.Limits, t.KeyPair, t.Vrf)
	case tasks.SnapshotTimeout:
		return a, nil, nil
	default:
		return a, nil, a.Errorf(errors.Errorf(
			"unexpected internal task '%d' with data '%+v' received by %s State",
			task.TaskType, task.Data, a.String()))
	}
}

func (a *NGState) Score(p peer.Peer, score *proto.Score) (State, Async, error) {
	metrics.Score(score, p.Handshake().NodeName)
	if err := a.baseInfo.peers.UpdateScore(p, score); err != nil {
		return a, nil, a.Errorf(proto.NewInfoMsg(err))
	}
	nodeScore, err := a.baseInfo.storage.CurrentScore()
	if err != nil {
		return a, nil, a.Errorf(err)
	}
	if score.Cmp(nodeScore) == 1 {
		// received score is larger than local score
		return syncWithNewPeer(a, a.baseInfo, p)
	}
	return a, nil, nil
}

func (a *NGState) rollbackToStateFromCache(blockFromCache *proto.Block) error {
	previousBlockID := blockFromCache.Parent
	a.baseInfo.endorsements.Reset()
	a.baseInfo.endorsementIDsCache.Clear()
	err := a.baseInfo.storage.RollbackTo(previousBlockID, true)
	if err != nil {
		return errors.Wrapf(err, "failed to rollback to parent block '%s' of cached block '%s'",
			previousBlockID.String(), blockFromCache.ID.String())
	}
	_, err = a.baseInfo.blocksApplier.Apply(
		a.baseInfo.storage,
		[]*proto.Block{blockFromCache},
	)
	if err != nil {
		return errors.Wrapf(err, "failed to apply cached block %q", blockFromCache.ID.String())
	}
	return nil
}

func (a *NGState) rollbackToStateFromCacheInLightNode(parentID proto.BlockID) error {
	blockFromCache, okB := a.blocksCache.Get(parentID)
	snapshotFromCache, okS := a.blocksCache.GetSnapshot(parentID)
	if !okB && !okS {
		// no blocks in cache
		return nil
	}
	if !okS || !okB {
		if !okS {
			return a.Errorf(errors.Errorf("snapshot for block %s doesn't exist in cache", parentID.String()))
		}
		return a.Errorf(errors.Errorf("block %s doesn't exist in cache", parentID.String()))
	}
	a.baseInfo.logger.Debug("Re-applying block from cache", "state", a.String(),
		"blockID", blockFromCache.ID.String())
	previousBlockID := blockFromCache.Parent
	a.baseInfo.endorsements.Reset()
	a.baseInfo.endorsementIDsCache.Clear()
	err := a.baseInfo.storage.RollbackTo(previousBlockID, true)
	if err != nil {
		return errors.Wrapf(err, "failed to rollback to parent block '%s' of cached block '%s'",
			previousBlockID.String(), blockFromCache.ID.String())
	}
	_, err = a.baseInfo.blocksApplier.ApplyWithSnapshots(
		a.baseInfo.storage,
		[]*proto.Block{blockFromCache},
		[]*proto.BlockSnapshot{snapshotFromCache},
	)
	if err != nil {
		return errors.Wrapf(err, "failed to apply cached block %q", blockFromCache.ID.String())
	}
	return nil
}

// Block handles the key-block reception in NG state. This event occurs only on key-blocks.
func (a *NGState) Block(peer peer.Peer, block *proto.Block) (State, Async, error) {
	a.baseInfo.CancelCleanUTX() // cancel UTX cleaning task if it was scheduled
	ok, err := a.baseInfo.blocksApplier.BlockExists(a.baseInfo.storage, block)
	if err != nil {
		return a, nil, a.Errorf(errors.Wrapf(err, "peer '%s'", peer.ID()))
	}
	if ok {
		return a, nil, a.Errorf(proto.NewInfoMsg(errors.Errorf("Block '%s' already exists", block.BlockID().String())))
	}

	height, errHeight := a.baseInfo.storage.Height()
	if errHeight != nil {
		return a, nil, a.Errorf(errHeight)
	}
	metrics.BlockReceived(block, peer.Handshake().NodeName)

	blockHeight := height + 1
	top := a.baseInfo.storage.TopBlock()
	// Check if the parent on the top of blockchain.
	if top.BlockID() != block.Parent {
		// The block does not refer to last block, try to lookup for the parent in the blocks cache.
		if rpErr := a.restoreParent(block, top); rpErr != nil {
			return a, nil, a.Errorf(rpErr)
		}
	}
	// The parent is on the top of the blockchain.
	if a.baseInfo.enableLightMode {
		defer func() {
			pe := extension.NewPeerExtension(peer, a.baseInfo.scheme, a.baseInfo.netLogger)
			pe.AskBlockSnapshot(block.BlockID())
		}()
		st, timeoutTask := newWaitSnapshotState(a.baseInfo, block, a.blocksCache)
		return st, tasks.Tasks(timeoutTask), nil
	}
	_, err = a.baseInfo.blocksApplier.Apply(
		a.baseInfo.storage,
		[]*proto.Block{block},
	)
	if err != nil {
		// Suspend peer if not empty.
		if !a.baseInfo.syncPeer.IsEmpty() {
			if errs.IsValidationError(err) || errs.IsValidationError(errors.Cause(err)) {
				a.baseInfo.logger.Debug("Suspending peer because of blocks application error",
					slog.String("state", a.String()),
					slog.String("peer", a.baseInfo.syncPeer.GetPeer().ID().String()), logging.Error(err))
				a.baseInfo.peers.AddToBlackList(a.baseInfo.syncPeer.GetPeer(), time.Now(), err.Error())
			}
		}
		return a, nil, a.Errorf(errors.Wrapf(err, "failed to apply block %s", block.BlockID()))
	}
	metrics.BlockApplied(block, blockHeight)
	a.baseInfo.endorsements.Reset()
	a.blocksCache.Clear()
	a.blocksCache.AddBlockState(block)
	a.baseInfo.scheduler.Reschedule()
	a.baseInfo.actions.SendBlock(block)
	a.baseInfo.actions.SendScore(a.baseInfo.storage)
	a.baseInfo.CleanUtx()

	// Form endorsements for every wallet's key.
	finalityActivated, errFin := a.baseInfo.storage.IsActiveAtHeight(int16(settings.DeterministicFinality), blockHeight)
	if errFin != nil {
		return a, nil, a.Errorf(errFin)
	}

	if a.baseInfo.embeddedWallet != nil && finalityActivated {
		sks, wErr := a.baseInfo.embeddedWallet.BLSSecretKeys()
		if wErr != nil {
			return a, nil, a.Errorf(fmt.Errorf("failed to retrieve BLS keys from wallet: %w", wErr))
		}
		enErr := a.endorseParentWithEachKey(sks, block, blockHeight)
		if enErr != nil {
			return a, nil, a.Errorf(errors.Wrapf(enErr, "failed to endorse parent block with available keys"))
		}
	}
	return newNGState(a.baseInfo), nil, nil
}

func (a *NGState) restoreParent(block, top *proto.Block) error {
	a.baseInfo.logger.Debug("Key-block has parent which is not the top block",
		slog.String("state", a.String()), slog.String("blockID", block.ID.String()),
		slog.String("parent", block.Parent.String()), slog.String("top", top.ID.String()))
	if cachedBlock, cacheHit := a.blocksCache.Get(block.Parent); cacheHit {
		// The parent found in the cache, re-apply it to the blockchain.
		a.baseInfo.logger.Debug("Re-applying block from cache", slog.String("state", a.String()),
			slog.String("blockID", cachedBlock.ID.String()))
		var reApplyErr error
		if a.baseInfo.enableLightMode {
			reApplyErr = a.rollbackToStateFromCacheInLightNode(block.Parent)
		} else {
			reApplyErr = a.rollbackToStateFromCache(cachedBlock)
		}
		return reApplyErr
	}
	return fmt.Errorf("no block '%s' found in cache", block.Parent.String())
}

func (a *NGState) endorseParentWithEachKey(
	sks []bls.SecretKey,
	block *proto.Block,
	blockHeight proto.Height,
) error {
	// Check current generators set.
	gs, err := a.baseInfo.storage.CommittedGenerators(blockHeight)
	if err != nil && !errors.Is(err, state.ErrNoGeneratorsSet) {
		return a.Errorf(errors.Wrapf(err, "failed to get generators for block '%s'", block.BlockID()))
	}
	if errors.Is(err, state.ErrNoGeneratorsSet) || len(gs) == 0 {
		slog.Debug("Generator set is empty, skipping block endorsement", slog.Uint64("height", blockHeight))
		return nil
	}

	// Following variables are used for logging only.
	var periodStart uint32
	if slog.Default().Enabled(context.Background(), slog.LevelDebug) {
		activationHeight, ahErr := a.baseInfo.storage.ActivationHeight(int16(settings.DeterministicFinality))
		if ahErr != nil {
			return a.Errorf(errors.Wrapf(ahErr, "failed to get activation height for finality %s", block.BlockID()))
		}
		var gpErr error
		periodStart, gpErr = state.CurrentGenerationPeriodStart(activationHeight, blockHeight, a.baseInfo.generationPeriod)
		if gpErr != nil {
			return a.Errorf(errors.Wrapf(gpErr, "failed to get current generation period, block %s", block.BlockID()))
		}
	}
	for i := range sks {
		sk := sks[i]
		pk, pkErr := sk.PublicKey()
		if pkErr != nil {
			return a.Errorf(fmt.Errorf("failed to get BLS public key for seed at index %d: %w", i, pkErr))
		}
		slog.Debug("Trying to endorse block with wallet's BLS Public Key",
			slog.Int("SeedIndex", i), slog.String("BLS PublicKey", pk.String()),
			slog.Any("BlockID", block.BlockID()), slog.Any("GenerationPeriodStart", periodStart))

		g, gErr := a.baseInfo.storage.FindGenerator(blockHeight, state.ByBLSPublicKey(pk))
		if gErr != nil {
			slog.Warn("Wallet's BLS public key is not in the generators set",
				slog.String("BLS PublicKey", pk.String()), logging.Error(gErr))
			continue
		}
		if g.Balance == 0 {
			slog.Debug("Wallet's BLS public key has insufficient generation balance",
				slog.Int("SeedIndex", i), slog.String("BLS PublicKey", pk.String()),
				slog.Any("BlockID", block.BlockID()), slog.Any("GenerationPeriodStart", periodStart))
			continue
		}
		if enErr := a.Endorse(blockHeight, block.Parent, g, sk); enErr != nil {
			return a.Errorf(errors.Wrapf(enErr, "failed to endorse parent block"))
		}
	}
	return nil
}

func (a *NGState) BlockEndorsement(blockEndorsement *proto.BlockEndorsement) (State, Async, error) {
	slog.Debug("Received a block endorsement",
		"EndorserIndex", blockEndorsement.EndorserIndex,
		"FinalizedBlockID", blockEndorsement.FinalizedBlockID,
		"FinalizedBlockHeight", blockEndorsement.FinalizedBlockHeight,
		"EndorsedBlockID", blockEndorsement.EndorsedBlockID,
		"Signature", blockEndorsement.Signature.String())
	id, idErr := endorsementID(blockEndorsement)
	if idErr != nil {
		return a, nil, a.Errorf(errors.Wrap(idErr, "failed to compute endorsement ID"))
	}
	if a.baseInfo.endorsementIDsCache.SeenEndorsement(id) {
		slog.Debug("Duplicate block endorsement received, skipping",
			"EndorserIndex", blockEndorsement.EndorserIndex,
			"EndorsedBlockID", blockEndorsement.EndorsedBlockID)
		return a, nil, nil
	}

	defer a.baseInfo.endorsementIDsCache.RememberEndorsement(id)

	top := a.baseInfo.storage.TopBlock()
	h, err := a.baseInfo.storage.Height()
	if err != nil {
		return a, nil, a.Errorf(errors.Wrapf(err, "failed to retrieve current height"))
	}
	generatorIndex, err := safecast.Convert[uint32](blockEndorsement.EndorserIndex)
	if err != nil {
		return a, nil, a.Errorf(errors.Wrapf(err, "failed to convert endorser index to uint32"))
	}
	gi, err := a.baseInfo.storage.FindGenerator(h, state.ByIndex(generatorIndex))
	if err != nil {
		return a, nil, a.Errorf(errors.Wrapf(err, "failed to find generator by index"))
	}
	if gi.Ban {
		slog.Debug("Block endorsement from banned generator received",
			"EndorserIndex", blockEndorsement.EndorserIndex,
			"FinalizedBlockID", blockEndorsement.FinalizedBlockID,
			"FinalizedBlockHeight", blockEndorsement.FinalizedBlockHeight,
			"EndorsedBlockID", blockEndorsement.EndorsedBlockID,
			"Signature", blockEndorsement.Signature.String())
		return a, nil, a.Errorf(errors.Errorf("generator with index %d is banned", generatorIndex))
	}
	if gi.Balance == 0 {
		slog.Debug("Block endorsement from generator with insufficient balance received",
			"EndorserIndex", blockEndorsement.EndorserIndex,
			"FinalizedBlockID", blockEndorsement.FinalizedBlockID,
			"FinalizedBlockHeight", blockEndorsement.FinalizedBlockHeight,
			"EndorsedBlockID", blockEndorsement.EndorsedBlockID,
			"Signature", blockEndorsement.Signature.String())
		return a, nil, a.Errorf(errors.Errorf("generator with index %d has insufficient balance", generatorIndex))
	}
	if routeErr := a.routeBlockEndorsement(blockEndorsement, gi, top.Parent); routeErr != nil {
		return a, nil, a.Errorf(routeErr)
	}
	return a, nil, nil
}

// routeBlockEndorsement classifies the endorsement as conflicting or valid and acts accordingly:
// conflicting endorsements are recorded and forwarded once; valid endorsements are validated,
// added to the pool, and forwarded if accepted.
func (a *NGState) routeBlockEndorsement(
	blockEndorsement *proto.BlockEndorsement,
	gi state.GeneratorInfo,
	parentBlockID proto.BlockID,
) error {
	localFinalizedHeight, err := a.baseInfo.storage.LastFinalizedHeight()
	if err != nil {
		return errors.Wrapf(err, "failed to get last local finalized height")
	}
	conflict, err := a.isConflictingEndorsement(blockEndorsement, localFinalizedHeight)
	if err != nil {
		return errors.Wrapf(err, "failed to check if endorsement is conflicting")
	}
	if conflict {
		slog.Info("Conflicting endorsement detected", slog.Any("endorserIndex", blockEndorsement.EndorserIndex),
			slog.Any("finalizedBlockHeight", blockEndorsement.FinalizedBlockHeight),
			slog.String("finalizedBlockID", blockEndorsement.FinalizedBlockID.String()),
			slog.String("endorsedBlockID", blockEndorsement.EndorsedBlockID.String()),
		)
		// The block finalizer rejects a voting with a badly signed conflict, so such a conflict must neither
		// evict the generator's good endorsement nor get into the miner's votings or be forwarded to peers.
		valid, vErr := verifyEndorsementSignature(blockEndorsement, gi.BLSPublicKey)
		if vErr != nil {
			return vErr
		}
		if !valid {
			slog.Debug("Conflicting block endorsement with invalid BLS signature ignored",
				"EndorserIndex", blockEndorsement.EndorserIndex)
			return nil
		}
		if a.baseInfo.endorsements.AddConflict(blockEndorsement) {
			a.baseInfo.actions.SendEndorseBlock(blockEndorsement)
			slog.Debug("Forwarded conflicting block endorsement",
				"EndorserIndex", blockEndorsement.EndorserIndex,
				"FinalizedBlockID", blockEndorsement.FinalizedBlockID,
				"FinalizedBlockHeight", blockEndorsement.FinalizedBlockHeight,
				"EndorsedBlockID", blockEndorsement.EndorsedBlockID,
				"Signature", blockEndorsement.Signature.String())
		}
		return nil
	}
	// Validate round membership before adding to the pool. Following the Scala node, a valid endorsement must
	// carry exactly the round's finalized height: all good endorsements are aggregated into a single signature
	// over one finalized height, so an endorsement for an older (canonical) height would break the voting.
	if proto.Height(blockEndorsement.FinalizedBlockHeight) != localFinalizedHeight {
		slog.Debug("Block endorsement with non-current finalized height ignored",
			"EndorserIndex", blockEndorsement.EndorserIndex,
			"FinalizedBlockHeight", blockEndorsement.FinalizedBlockHeight)
		return nil
	}
	if parentBlockID != blockEndorsement.EndorsedBlockID {
		slog.Debug("Block endorsement for non-current parent block ignored",
			"EndorserIndex", blockEndorsement.EndorserIndex,
			"EndorsedBlockID", blockEndorsement.EndorsedBlockID,
			"ExpectedParent", parentBlockID)
		return nil
	}
	valid, err := verifyEndorsementSignature(blockEndorsement, gi.BLSPublicKey)
	if err != nil {
		return err
	}
	if !valid {
		slog.Debug("Block endorsement with invalid BLS signature ignored",
			"EndorserIndex", blockEndorsement.EndorserIndex)
		return nil
	}
	added, addErr := a.baseInfo.endorsements.Add(blockEndorsement, gi.BLSPublicKey, gi.Balance)
	if addErr != nil {
		return errors.Errorf("failed to add an endorsement, %v", addErr)
	}
	if !added {
		slog.Debug("Block endorsement was ignored",
			"EndorserIndex", blockEndorsement.EndorserIndex,
			"FinalizedBlockID", blockEndorsement.FinalizedBlockID,
			"FinalizedBlockHeight", blockEndorsement.FinalizedBlockHeight,
			"EndorsedBlockID", blockEndorsement.EndorsedBlockID,
			"Signature", blockEndorsement.Signature.String())
		return nil
	}
	a.baseInfo.actions.SendEndorseBlock(blockEndorsement)
	slog.Debug("Forwarded a block endorsement",
		"EndorserIndex", blockEndorsement.EndorserIndex,
		"FinalizedBlockID", blockEndorsement.FinalizedBlockID,
		"FinalizedBlockHeight", blockEndorsement.FinalizedBlockHeight,
		"EndorsedBlockID", blockEndorsement.EndorsedBlockID,
		"Signature", blockEndorsement.Signature.String())
	return nil
}

// verifyEndorsementSignature reports whether the endorsement is signed with the given generator's BLS key.
func verifyEndorsementSignature(e *proto.BlockEndorsement, pk bls.PublicKey) (bool, error) {
	msg, err := e.CryptoMessage().Bytes()
	if err != nil {
		return false, errors.Wrapf(err, "failed to compute endorsement crypto message")
	}
	ok, _ := bls.Verify(pk, msg, e.Signature)
	return ok, nil
}

func (a *NGState) isConflictingEndorsement(
	endorsement *proto.BlockEndorsement, localFinalizedHeight proto.Height,
) (bool, error) {
	efh := proto.Height(endorsement.FinalizedBlockHeight)
	if efh > localFinalizedHeight {
		return false, nil
	}
	localHeader, err := a.baseInfo.storage.HeaderByHeight(efh)
	if err != nil {
		return false, fmt.Errorf("failed to retrieve header by height for endorsement: %w", err)
	}
	return endorsement.FinalizedBlockID != localHeader.BlockID(), nil
}

func (a *NGState) getCurrentFinalizationVoting(height proto.Height) (*proto.FinalizationVoting, error) {
	blockFinalization, err := a.tryGetCurrentFinalizationVoting(height)
	if err != nil {
		if errors.Is(err, errNoEndorsements) {
			slog.Debug("Skipping finalization voting: no endorsements available", slog.Uint64("height", height))
			return nil, err
		}
		slog.Error("Failed to build finalization voting", slog.Uint64("height", height), logging.Error(err))
		return nil, err
	}
	return blockFinalization, nil
}

func (a *NGState) tryGetCurrentFinalizationVoting(height proto.Height) (*proto.FinalizationVoting, error) {
	// No finalization if there are no pending changes since the last produced voting.
	if !a.baseInfo.endorsements.HasUpdate() {
		return nil, errNoEndorsements
	}

	generators, err := a.baseInfo.storage.CommittedGenerators(height)
	if err != nil {
		return nil, fmt.Errorf("failed to get committed generators at height %d: %w", height, err)
	}
	if len(generators) == 0 {
		slog.Debug("No committed generators found, skipping finalization voting")
	}

	// The round's finalized height is required for votings with conflicting endorsements only.
	// It is the same height the incoming endorsements are checked against in routeBlockEndorsement.
	roundFinalizedHeight, err := a.baseInfo.storage.LastFinalizedHeight()
	if err != nil {
		return nil, fmt.Errorf("failed to get last finalized height: %w", err)
	}
	finalization, err := a.baseInfo.endorsements.FormFinalization(roundFinalizedHeight)
	if err != nil {
		return nil, err
	}
	// The block finalizer rejects a voting whose finalized height is not less than the parent block height
	// (height - 1), as the Scala node does. Such a voting can only be formed at heights <= 2 or right after
	// a soft rollback to the last finalized block. Skip it instead of producing a microblock that fails to apply.
	if finalization.FinalizedBlockHeight+1 >= height {
		slog.Debug("Skipping finalization voting for the parent block height",
			slog.Uint64("height", height), slog.Uint64("finalizedBlockHeight", finalization.FinalizedBlockHeight))
		return nil, errNoEndorsements
	}
	return &finalization, nil
}

func (a *NGState) MinedBlock(
	block *proto.Block, limits proto.MiningLimits, keyPair proto.KeyPair, vrf []byte,
) (State, Async, error) {
	// Defer rescheduling to the end of the function to ensure that
	// the scheduler is rescheduled even if an error occurs.
	//
	// For example, an error may occur when applying a scheduled block after a rollback.
	// Without this deferred call, the scheduler would not be rescheduled,
	// and the next block would not be generated without an external trigger.
	defer a.baseInfo.scheduler.Reschedule()

	height, heightErr := a.baseInfo.storage.Height()
	if heightErr != nil {
		return a, nil, a.Errorf(heightErr)
	}

	metrics.BlockMined(block)
	err := a.baseInfo.storage.Map(func(state state.NonThreadSafeState) error {
		var err error
		_, err = a.baseInfo.blocksApplier.Apply(
			state,
			[]*proto.Block{block},
		)
		return err
	})
	if err != nil {
		slog.Warn("Failed to apply generated key block", slog.String("state", a.String()),
			slog.String("blockID", block.ID.String()), logging.Error(err))
		metrics.BlockDeclined(block)
		return a, nil, a.Errorf(err)
	}
	metrics.BlockApplied(block, height+1)
	metrics.Utx(a.baseInfo.utx.Len())
	slog.Info("Generated key block successfully applied to state", "state", a.String(),
		"blockID", block.ID.String())

	a.baseInfo.endorsements.Reset()
	a.blocksCache.Clear()
	a.blocksCache.AddBlockState(block)
	a.baseInfo.actions.SendBlock(block)
	a.baseInfo.actions.SendScore(a.baseInfo.storage)
	a.baseInfo.CleanUtx()

	return a, tasks.Tasks(tasks.NewMineMicroTask(0, block, limits, keyPair, vrf)), nil
}

func (a *NGState) Endorse(height proto.Height, parentBlockID proto.BlockID,
	endorser state.GeneratorInfo, endorserSK bls.SecretKey) error {
	msg, err := a.baseInfo.storage.BuildLocalEndorsementMessage(height, parentBlockID)
	if err != nil {
		return a.Errorf(errors.Wrap(err, "failed to build local endorsement message"))
	}
	cmb, err := msg.Bytes()
	if err != nil {
		return a.Errorf(errors.Wrap(err, "failed to create endorsement message"))
	}
	signature, err := bls.Sign(endorserSK, cmb)
	if err != nil {
		return a.Errorf(errors.Wrap(err, "failed to sign block endorsement"))
	}
	endorseParentBlock := &proto.BlockEndorsement{
		EndorserIndex:        endorser.Index,
		FinalizedBlockID:     msg.FinalizedBlockID,
		FinalizedBlockHeight: msg.FinalizedBlockHeight,
		EndorsedBlockID:      msg.EndorsedBlockID,
		Signature:            signature,
	}
	id, idErr := endorsementID(endorseParentBlock)
	if idErr != nil {
		return a.Errorf(errors.Wrap(idErr, "failed to compute endorsement id"))
	}
	slog.Debug("Formed endorsement message", slog.String("endorsementID", id.String()),
		slog.Any("endorserIndex", endorser.Index), slog.String("signature", signature.String()))
	return a.addAndBroadcastOwnEndorsement(endorseParentBlock, endorser, id)
}

func (a *NGState) addAndBroadcastOwnEndorsement(
	parentBlockEndorsement *proto.BlockEndorsement,
	endorser state.GeneratorInfo,
	id crypto.Digest,
) error {
	added, addErr := a.baseInfo.endorsements.Add(
		parentBlockEndorsement,
		endorser.BLSPublicKey,
		endorser.Balance,
	)
	if addErr != nil {
		return errors.Errorf("failed to add an endorsement, %v", addErr)
	}

	a.baseInfo.endorsementIDsCache.RememberEndorsement(id)
	if !added {
		// This should probably never happen.
		slog.Debug("Invalid block endorsement was formed",
			"EndorserIndex", parentBlockEndorsement.EndorserIndex,
			"FinalizedBlockID", parentBlockEndorsement.FinalizedBlockID,
			"FinalizedBlockHeight", parentBlockEndorsement.FinalizedBlockHeight,
			"EndorsedBlockID", parentBlockEndorsement.EndorsedBlockID,
			"Signature", parentBlockEndorsement.Signature.String())
		return nil
	}
	a.baseInfo.actions.SendEndorseBlock(parentBlockEndorsement)
	slog.Debug("Sent a block endorsement",
		"EndorserIndex", parentBlockEndorsement.EndorserIndex,
		"FinalizedBlockID", parentBlockEndorsement.FinalizedBlockID,
		"FinalizedBlockHeight", parentBlockEndorsement.FinalizedBlockHeight,
		"EndorsedBlockID", parentBlockEndorsement.EndorsedBlockID,
		"Signature", parentBlockEndorsement.Signature.String())
	return nil
}

func (a *NGState) MicroBlock(p peer.Peer, micro *proto.MicroBlock) (State, Async, error) {
	metrics.MicroBlockReceived(micro, p.Handshake().NodeName)
	if !a.baseInfo.enableLightMode {
		block, err := a.checkAndAppendMicroBlock(micro) // the TopBlock() is used here
		if err != nil {
			metrics.MicroBlockDeclined(micro)
			return a, nil, a.Errorf(err)
		}

		a.baseInfo.logger.Debug("Received microblock successfully applied to state",
			"state", a.String(), "blockID", block.BlockID(), "ref", micro.Reference)
		a.baseInfo.MicroBlockCache.AddMicroBlock(block.BlockID(), micro)
		a.blocksCache.AddBlockState(block)
		a.baseInfo.scheduler.Reschedule()
		// Notify all connected peers about new microblock, send them microblock inv network message
		if inv, ok := a.baseInfo.MicroBlockInvCache.Get(block.BlockID()); ok {
			//TODO: We have to exclude from recipients peers that already have this microblock
			if err = broadcastMicroBlockInv(a.baseInfo, inv); err != nil {
				return a, nil, a.Errorf(errors.Wrap(err, "failed to handle microblock message"))
			}
		}
		return a, nil, nil
	}
	defer func() {
		pe := extension.NewPeerExtension(p, a.baseInfo.scheme, a.baseInfo.netLogger)
		pe.AskMicroBlockSnapshot(micro.TotalBlockID)
	}()
	st, timeoutTask := newWaitMicroSnapshotState(a.baseInfo, micro, a.blocksCache)
	return st, tasks.Tasks(timeoutTask), nil
}

// mineMicro handles a new microblock generated by miner.
func (a *NGState) mineMicro(
	minedBlock *proto.Block, rest proto.MiningLimits, keyPair proto.KeyPair, vrf []byte,
) (State, Async, error) {
	// Detect stale tasks before doing any work. A task becomes stale when the state
	// advances past the block it was created for while the task was waiting for execution.
	topBlock := a.baseInfo.storage.TopBlock()
	if !minedBlock.BlockID().Equals(topBlock.BlockID()) {
		if minedBlock.BlockID().Equals(topBlock.Parent) {
			// Expected at every new key-block: a new key block was applied on top of
			// our mined block while this MineMicro task was waiting.
			slog.Debug("Micro-block generation task dropped, new key-block was applied",
				"topBlock", topBlock.BlockID().String(), "minedBlock", minedBlock.BlockID().String())
			return a, nil, nil
		}
		slog.Warn("Micro-block generation task dropped, state has moved past mined block",
			"topBlock", topBlock.BlockID().String(), "minedBlock", minedBlock.BlockID().String())
		return a, nil, a.Errorf(proto.NewInfoMsg(miner.ErrStateChanged))
	}

	height, heightErr := a.baseInfo.storage.Height()
	if heightErr != nil {
		return a, nil, a.Errorf(heightErr)
	}
	finalityActivated, err := a.baseInfo.storage.IsActiveAtHeight(int16(settings.DeterministicFinality), height+1)
	if err != nil {
		return a, nil, a.Errorf(err)
	}
	var finalizationVoting *proto.FinalizationVoting
	if finalityActivated {
		// TODO: remove height parameter from the following function. Micro-block mining operates only on current
		//  generator set.
		finalizationVoting, err = a.getCurrentFinalizationVoting(height)
		if err != nil && !errors.Is(err, errNoFinalization) && !errors.Is(err, errNoEndorsements) {
			return a, nil, a.Errorf(err)
		}
		if finalizationVoting != nil {
			slog.Debug("Formed non-empty block finalization field")
		}
	}
	block, micro, rest, err := a.baseInfo.microMiner.Micro(minedBlock, rest, keyPair, finalizationVoting)
	switch {
	case errors.Is(err, miner.ErrNoTransactions) || errors.Is(err, miner.ErrBlockIsFull): // no txs to include in micro
		a.baseInfo.logger.Debug(
			"No transactions to put in microblock",
			slog.String("state", a.String()),
			logging.Error(err),
			slog.Any("miningLimits", rest),
		)
		return a, tasks.Tasks(tasks.NewMineMicroTask(a.baseInfo.microblockInterval, minedBlock, rest, keyPair, vrf)), nil
	case errors.Is(err, miner.ErrStateChanged):
		return a, nil, a.Errorf(proto.NewInfoMsg(err))
	case err != nil:
		return a, nil, a.Errorf(errors.Wrap(err, "failed to generate microblock"))
	}
	metrics.MicroBlockMined(micro, block.TransactionCount)
	if micro.PartialFinalization != nil {
		slog.Debug("Mined micro-block with non-empty finalization voting")
	}
	err = a.baseInfo.storage.Map(func(s state.NonThreadSafeState) error {
		_, er := a.baseInfo.blocksApplier.ApplyMicro(s, block)
		return er
	})
	if err != nil {
		return a, nil, a.Errorf(err)
	}
	a.baseInfo.logger.Debug("Generated microblock successfully applied to state", "state", a.String(),
		"blockID", block.BlockID(), "ref", micro.Reference)
	if finalizationVoting != nil {
		// Advance the committed watermarks only after the microblock is successfully applied.
		// If the microblock had failed, HasUpdate would remain true and the voting would be
		// re-produced in the next microblock.
		a.baseInfo.endorsements.CommitFinalization()
	}
	a.blocksCache.AddBlockState(block)
	a.baseInfo.scheduler.Reschedule()
	metrics.MicroBlockApplied(micro)
	a.baseInfo.CleanUtx()
	inv := proto.NewUnsignedMicroblockInv(
		micro.SenderPK,
		block.BlockID(),
		micro.Reference)
	err = inv.Sign(keyPair.Secret, a.baseInfo.scheme)
	if err != nil {
		return a, nil, a.Errorf(err)
	}

	if err = broadcastMicroBlockInv(a.baseInfo, inv); err != nil {
		return a, nil, a.Errorf(errors.Wrap(err, "failed to broadcast generated microblock"))
	}

	blockchainHeight, err := a.baseInfo.storage.Height()
	if err != nil {
		return a, nil, a.Errorf(errors.Wrap(err, "failed to get blockchain height"))
	}
	// here the blockchainHeight is equal to lastBlockHeight because we are appending a microblock to the last block
	lastBlockHeight := blockchainHeight
	ok, err := a.baseInfo.storage.IsActiveLightNodeNewBlocksFields(lastBlockHeight)
	if err != nil {
		return a, nil, a.Errorf(err)
	}
	if ok {
		sh, errSh := a.baseInfo.storage.SnapshotStateHashAtHeight(lastBlockHeight)
		if errSh != nil {
			return a, nil, a.Errorf(errSh)
		}
		micro.StateHash = &sh
	}
	a.baseInfo.MicroBlockCache.AddMicroBlock(block.BlockID(), micro)
	a.baseInfo.MicroBlockInvCache.Add(block.BlockID(), inv)

	return a, tasks.Tasks(tasks.NewMineMicroTask(a.baseInfo.microblockInterval, block, rest, keyPair, vrf)), nil
}

// checkAndAppendMicroBlock checks that microblock is appendable and appends it.
func (a *NGState) checkAndAppendMicroBlock(
	micro *proto.MicroBlock,
) (*proto.Block, error) {
	top := a.baseInfo.storage.TopBlock()  // Get the last block
	if top.BlockID() != micro.Reference { // Microblock doesn't refer to last block
		err := errors.Errorf("microblock TBID '%s' refer to block ID '%s' but last block ID is '%s'",
			micro.TotalBlockID.String(), micro.Reference.String(), top.BlockID().String())
		metrics.MicroBlockDeclined(micro)
		return &proto.Block{}, proto.NewInfoMsg(err)
	}
	ok, err := micro.VerifySignature(a.baseInfo.scheme)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.Errorf("microblock '%s' has invalid signature", micro.TotalBlockID.String())
	}
	newBlock, err := proto.AppendMicroBlock(top, micro, a.baseInfo.scheme)
	if err != nil {
		return nil, err
	}
	newBlock.BlockSignature = micro.TotalResBlockSigField
	ok, err = newBlock.VerifySignature(a.baseInfo.scheme)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("incorrect signature for applied microblock")
	}
	err = newBlock.GenerateBlockID(a.baseInfo.scheme)
	if err != nil {
		return nil, errors.Wrap(err, "NGState microBlockByID: failed generate block id")
	}
	err = a.baseInfo.storage.Map(func(state state.State) error {
		_, er := a.baseInfo.blocksApplier.ApplyMicro(state, newBlock)
		return er
	})

	if err != nil {
		metrics.MicroBlockDeclined(micro)
		return nil, errors.Wrap(err, "failed to apply created from micro block")
	}
	metrics.MicroBlockApplied(micro)
	a.baseInfo.CleanUtx()
	return newBlock, nil
}

func (a *NGState) MicroBlockInv(p peer.Peer, inv *proto.MicroBlockInv) (State, Async, error) {
	metrics.MicroBlockInv(inv, p.Handshake().NodeName)
	existed := a.baseInfo.invRequester.Request(p, inv.TotalBlockID)
	if existed {
		a.baseInfo.logger.Debug("Microblock inv received, but block already in cache", "state", a.String(),
			"blockID", inv.TotalBlockID)
	} else {
		a.baseInfo.logger.Debug("Microblock inv received, requesting block from peer", "state", a.String(),
			"blockID", inv.TotalBlockID, "peer", p.ID())
	}
	a.baseInfo.MicroBlockInvCache.Add(inv.TotalBlockID, inv)
	return a, nil, nil
}

func (a *NGState) Halt() (State, Async, error) {
	return newHaltState(a.baseInfo)
}

type blockStatesCache struct {
	blockStates map[proto.BlockID]proto.Block
	snapshots   map[proto.BlockID]proto.BlockSnapshot
	logger      *slog.Logger
	stateName   string
}

func newBlockStatesCache(logger *slog.Logger, stateName string) blockStatesCache {
	return blockStatesCache{
		blockStates: map[proto.BlockID]proto.Block{},
		snapshots:   map[proto.BlockID]proto.BlockSnapshot{},
		logger:      logger,
		stateName:   stateName,
	}
}

func (c *blockStatesCache) AddBlockState(block *proto.Block) {
	c.blockStates[block.ID] = *block
	c.logger.Debug("Block added to cache", "state", c.stateName, "blockID", block.ID.String(),
		"size", len(c.blockStates))
}

func (c *blockStatesCache) AddSnapshot(blockID proto.BlockID, snapshot proto.BlockSnapshot) {
	c.snapshots[blockID] = snapshot
	c.logger.Debug("Snapshot added to cache", "state", c.stateName, "blockID", blockID.String(),
		"size", len(c.snapshots))
}

func (c *blockStatesCache) Clear() {
	c.blockStates = map[proto.BlockID]proto.Block{}
	c.snapshots = map[proto.BlockID]proto.BlockSnapshot{}
	c.logger.Debug("Block cache is empty", "state", c.stateName)
}

func (c *blockStatesCache) Get(blockID proto.BlockID) (*proto.Block, bool) {
	block, ok := c.blockStates[blockID]
	if !ok {
		return nil, false
	}
	return &block, true
}

func (c *blockStatesCache) GetSnapshot(blockID proto.BlockID) (*proto.BlockSnapshot, bool) {
	snapshot, ok := c.snapshots[blockID]
	if !ok {
		return nil, false
	}
	return &snapshot, true
}

func initNGStateInFSM(state *StateData, fsm *stateless.StateMachine, info BaseInfo) {
	var ngSkipMessageList = proto.PeerMessageIDs{
		proto.ContentIDMicroBlockSnapshot,
		proto.ContentIDBlockSnapshot,
	}
	fsm.Configure(NGStateName).
		OnEntry(func(_ context.Context, _ ...any) error {
			info.skipMessageList.SetList(ngSkipMessageList)
			return nil
		}).
		Ignore(BlockIDsEvent).
		Ignore(StartMiningEvent).
		Ignore(ChangeSyncPeerEvent).
		Ignore(StopSyncEvent).
		Ignore(BlockSnapshotEvent).
		Ignore(MicroBlockSnapshotEvent).
		PermitDynamic(StopMiningEvent,
			createPermitDynamicCallback(StopMiningEvent, state, func(_ ...any) (State, Async, error) {
				a, ok := state.State.(*NGState)
				if !ok {
					return a, nil, a.Errorf(errors.Errorf(
						"unexpected type '%T' expected '*NGState'", state.State))
				}
				return a.StopMining()
			})).
		PermitDynamic(TransactionEvent,
			createPermitDynamicCallback(TransactionEvent, state, func(args ...any) (State, Async, error) {
				a, ok := state.State.(*NGState)
				if !ok {
					return a, nil, a.Errorf(errors.Errorf(
						"unexpected type '%T' expected '*NGState'", state.State))
				}
				return a.Transaction(convertToInterface[peer.Peer](args[0]),
					convertToInterface[proto.Transaction](args[1]))
			})).
		PermitDynamic(TaskEvent,
			createPermitDynamicCallback(TaskEvent, state, func(args ...any) (State, Async, error) {
				a, ok := state.State.(*NGState)
				if !ok {
					return a, nil, a.Errorf(errors.Errorf(
						"unexpected type '%T' expected '*NGState'", state.State))
				}
				return a.Task(args[0].(tasks.AsyncTask))
			})).
		PermitDynamic(ScoreEvent,
			createPermitDynamicCallback(ScoreEvent, state, func(args ...any) (State, Async, error) {
				a, ok := state.State.(*NGState)
				if !ok {
					return a, nil, a.Errorf(errors.Errorf(
						"unexpected type '%T' expected '*NGState'", state.State))
				}
				return a.Score(convertToInterface[peer.Peer](args[0]), args[1].(*proto.Score))
			})).
		PermitDynamic(BlockEvent,
			createPermitDynamicCallback(BlockEvent, state, func(args ...any) (State, Async, error) {
				a, ok := state.State.(*NGState)
				if !ok {
					return a, nil, a.Errorf(errors.Errorf(
						"unexpected type '%T' expected '*NGState'", state.State))
				}
				return a.Block(convertToInterface[peer.Peer](args[0]), args[1].(*proto.Block))
			})).
		PermitDynamic(BlockEndorsementEvent,
			createPermitDynamicCallback(BlockEndorsementEvent, state, func(args ...any) (State, Async, error) {
				a, ok := state.State.(*NGState)
				if !ok {
					return a, nil, a.Errorf(errors.Errorf(
						"unexpected type '%T' expected '*NGState'", state.State))
				}
				endorse, ok := args[0].(*proto.BlockEndorsement)
				if !ok {
					return a, nil, a.Errorf(errors.Errorf("unexpected type %T, expected *proto.BlockEndorsement", args[0]))
				}
				return a.BlockEndorsement(endorse)
			})).
		PermitDynamic(MinedBlockEvent,
			createPermitDynamicCallback(MinedBlockEvent, state, func(args ...any) (State, Async, error) {
				a, ok := state.State.(*NGState)
				if !ok {
					return a, nil, a.Errorf(errors.Errorf(
						"unexpected type '%T' expected '*NGState'", state.State))
				}
				return a.MinedBlock(args[0].(*proto.Block), args[1].(proto.MiningLimits),
					args[2].(proto.KeyPair), args[3].([]byte))
			})).
		PermitDynamic(MicroBlockEvent,
			createPermitDynamicCallback(MicroBlockEvent, state, func(args ...any) (State, Async, error) {
				a, ok := state.State.(*NGState)
				if !ok {
					return a, nil, a.Errorf(errors.Errorf(
						"unexpected type '%T' expected '*NGState'", state.State))
				}
				return a.MicroBlock(convertToInterface[peer.Peer](args[0]), args[1].(*proto.MicroBlock))
			})).
		PermitDynamic(MicroBlockInvEvent,
			createPermitDynamicCallback(MicroBlockInvEvent, state, func(args ...any) (State, Async, error) {
				a, ok := state.State.(*NGState)
				if !ok {
					return a, nil, a.Errorf(errors.Errorf(
						"unexpected type '%T' expected '*NGState'", state.State))
				}
				return a.MicroBlockInv(convertToInterface[peer.Peer](args[0]), args[1].(*proto.MicroBlockInv))
			})).
		PermitDynamic(HaltEvent,
			createPermitDynamicCallback(HaltEvent, state, func(_ ...any) (State, Async, error) {
				a, ok := state.State.(*NGState)
				if !ok {
					return a, nil, a.Errorf(errors.Errorf(
						"unexpected type '%T' expected '*NGState'", state.State))
				}
				return a.Halt()
			}))
}
