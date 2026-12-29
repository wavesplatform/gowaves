package state

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/wavesplatform/gowaves/pkg/crypto/bls"
	"github.com/wavesplatform/gowaves/pkg/proto"
)

type finalizer struct {
	generators *generatorsStorage
	finality   *finality
	features   featuresState
}

func newFinalizer(generators *generatorsStorage, finality *finality, features featuresState) *finalizer {
	return &finalizer{
		generators: generators,
		finality:   finality,
		features:   features,
	}
}

func (f *finalizer) checkBlockFinalization(voting proto.FinalizationVoting, height proto.Height) error {
	// The finalized block height must be less than the parent block height (height - 1).
	// Written as FinalizedBlockHeight+1 >= height to avoid underflow of height-1; FinalizedBlockHeight
	// comes from an int32 protobuf field, so the addition cannot overflow.
	if voting.FinalizedBlockHeight+1 >= height {
		return fmt.Errorf("invalid finalization voting: finalized block height %d should be less than "+
			"parent block height %d", voting.FinalizedBlockHeight, height-1)
	}
	gs, err := f.generators.generators(height)
	if err != nil {
		if errors.Is(err, ErrNoGeneratorsSet) {
			return voting.CheckSizes(0)
		}
		return fmt.Errorf("failed to check block finalization: %w", err)
	}
	return voting.CheckSizes(gs.size())
}

// processBlockFinalization performs state updates required for block finalization
// and finalizes the block if all requirements are met.
//
// This function does not perform basic validation of FinalizationVoting,
// as it is handled earlier in the call stack by Validator.validateFinalizationVoting.
func (f *finalizer) processBlockFinalization(
	finalizationVoting proto.FinalizationVoting,
	block *proto.BlockHeader,
	height proto.Height,
) error {
	if err := f.checkBlockFinalization(finalizationVoting, height); err != nil {
		return err
	}
	blockID := block.BlockID()
	bgi, bg, err := f.generators.blockGenerator(height)
	if err != nil {
		return fmt.Errorf("failed to get block generator: %w", err)
	}
	if pErr := f.processConflictingEndorsements(
		finalizationVoting.ConflictEndorsements, finalizationVoting.FinalizedBlockHeight, bgi, height, blockID,
	); pErr != nil {
		return pErr
	}
	// Check that other endorsers are valid to endorse the parent block.
	pks, endorsersBalance, err := f.collectEndorsers(finalizationVoting.EndorserIndexes, bgi, height)
	if err != nil {
		return err
	}
	// Add block generator's balance to endorsers balance.
	endorsersBalance += bg.Balance // Balance of block generator already checked.
	if vErr := f.verifyAggregatedEndorsementSignature(finalizationVoting, block.Parent, pks); vErr != nil {
		return vErr
	}

	// A block is considered finalized if the total endorsers' balance is at least 2/3 of the committed
	// generators' total balance.
	totalGenerationBalance, err := f.generators.totalGenerationBalance(height)
	if err != nil {
		return err
	}
	if 3*endorsersBalance >= 2*totalGenerationBalance {
		finalizedHeight := height - 1
		slog.Debug("Block finalization achieved", slog.Uint64("finalizedHeight", finalizedHeight),
			slog.Uint64("blockHeight", height), slog.String("blockID", blockID.String()))
		if fErr := f.finality.updatePendingFinalization(finalizedHeight, blockID); fErr != nil {
			return fmt.Errorf("failed to update pending finalization: %w", fErr)
		}
	}
	return nil
}

// checkChallengedBlockFinalization checks the finalization voting of the original block of a challenge against the
// state. The original block is not a part of the blockchain, so its voting bans nobody and finalizes nothing.
//
// As for processBlockFinalization, the basic validation is done earlier by Validator.validateFinalizationVoting.
func (f *finalizer) checkChallengedBlockFinalization(original *proto.BlockHeader, height proto.Height) error {
	voting, hasVoting := original.GetFinalizationVoting()
	if !hasVoting {
		return nil
	}
	if err := f.checkBlockFinalization(voting, height); err != nil {
		return err
	}
	// The stored block generator is the challenger, find the generator of the original block.
	bg, err := f.generators.findGenerator(height, func(info GeneratorInfo) bool {
		return info.PublicKey == original.GeneratorPublicKey
	})
	if err != nil {
		return fmt.Errorf("failed to get generator of challenged block: %w", err)
	}
	if vErr := f.validateConflictingEndorsements(
		voting.ConflictEndorsements, voting.FinalizedBlockHeight, bg.Index, height,
	); vErr != nil {
		return vErr
	}
	pks, _, err := f.collectEndorsers(voting.EndorserIndexes, bg.Index, height)
	if err != nil {
		return err
	}
	return f.verifyAggregatedEndorsementSignature(voting, original.Parent, pks)
}

// collectEndorsers validates the generators referenced by the given endorser indexes and returns their BLS public
// keys along with their total generation balance.
func (f *finalizer) collectEndorsers(
	endorserIndexes []uint32, blockGeneratorIndex uint32, height proto.Height,
) ([]bls.PublicKey, uint64, error) {
	var endorsersBalance uint64 = 0
	pks := make([]bls.PublicKey, 0, len(endorserIndexes))
	for _, ei := range endorserIndexes {
		g, err := f.generators.generator(ei, height)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to get endorser by index %d: %w", ei, err)
		}
		if g.Ban {
			return nil, 0, fmt.Errorf("banned generator '%s' finalization voting found", g.Address.String())
		}
		if blockGeneratorIndex == ei {
			return nil, 0, fmt.Errorf("block generator with index %d found in finalization voting", blockGeneratorIndex)
		}
		balance := g.Balance
		if balance == 0 {
			return nil, 0, fmt.Errorf("generator '%s' with insufficient generation balance found in finalization voting",
				g.Address.String())
		}
		pks = append(pks, g.BLSPublicKey)
		endorsersBalance += balance
	}
	return pks, endorsersBalance, nil
}

// verifyAggregatedEndorsementSignature checks the aggregated signature of endorsements. Voting without endorsements,
// e.g. with conflicting endorsements only, carries no aggregated signature, so there is nothing to verify.
// FinalizationVoting.Validate, invoked earlier in the call stack, guarantees that such votings have no signature at
// all, the nil check below is only a defence in depth.
func (f *finalizer) verifyAggregatedEndorsementSignature(
	finalizationVoting proto.FinalizationVoting, parentID proto.BlockID, pks []bls.PublicKey,
) error {
	if len(pks) == 0 {
		return nil
	}
	if finalizationVoting.AggregatedEndorsementSignature == nil {
		return errors.New("no aggregated signature in finalization voting with endorsements")
	}
	msg, err := f.finality.buildRemoteEndorsementMessage(finalizationVoting.FinalizedBlockHeight, parentID)
	if err != nil {
		return err
	}
	mb, err := msg.Bytes()
	if err != nil {
		return fmt.Errorf("failed to serialize local endorsement crypto message: %w", err)
	}
	if !bls.VerifyAggregate(pks, mb, *finalizationVoting.AggregatedEndorsementSignature) {
		return errors.New("invalid aggregated signature of finalization voting")
	}
	return nil
}

// processConflictingEndorsements validates conflicting endorsements of the finalization voting and bans their
// generators. All endorsements are validated before any generator is banned, so a rejected block leaves no bans.
func (f *finalizer) processConflictingEndorsements(
	conflictingEndorsements []proto.BlockEndorsement,
	votingFinalizedHeight proto.Height,
	blockGeneratorIndex uint32,
	blockHeight proto.Height,
	blockID proto.BlockID,
) error {
	if vErr := f.validateConflictingEndorsements(
		conflictingEndorsements, votingFinalizedHeight, blockGeneratorIndex, blockHeight,
	); vErr != nil {
		return vErr
	}
	for _, ce := range conflictingEndorsements {
		// Ban generator of conflicting endorsement.
		if bErr := f.generators.banGenerator(ce.EndorserIndex, blockHeight, blockID); bErr != nil {
			return fmt.Errorf("failed to ban generator of conflicting endorsement with index %d: %w",
				ce.EndorserIndex, bErr)
		}
	}
	return nil
}

// validateConflictingEndorsements validates all conflicting endorsements of the finalization voting.
//
// A conflicting endorsement is valid if (as in Scala node's validateConflictingEndorsement):
//   - its endorser is not banned yet;
//   - its endorser has enough generating balance, since the Finality Improvements rules (feature 27);
//   - its endorser is not the block generator;
//   - its finalized height is in [1, votingFinalizedHeight];
//   - there is a block at its finalized height and the block ID differs from the endorsement's finalized block ID;
//   - its signature is valid.
//
// Endorser index bounds and duplicates are checked by generators storage and FinalizationVoting.Validate.
func (f *finalizer) validateConflictingEndorsements(
	conflictingEndorsements []proto.BlockEndorsement,
	votingFinalizedHeight proto.Height,
	blockGeneratorIndex uint32,
	blockHeight proto.Height,
) error {
	for _, ce := range conflictingEndorsements {
		vErr := f.validateConflictingEndorsement(ce, votingFinalizedHeight, blockGeneratorIndex, blockHeight)
		if vErr != nil {
			return vErr
		}
	}
	return nil
}

// validateConflictingEndorsement checks that the endorsement really conflicts with the canonical chain.
func (f *finalizer) validateConflictingEndorsement(
	ce proto.BlockEndorsement,
	votingFinalizedHeight proto.Height,
	blockGeneratorIndex uint32,
	blockHeight proto.Height,
) error {
	gi, err := f.generators.generator(ce.EndorserIndex, blockHeight)
	if err != nil {
		return fmt.Errorf("failed to get generator for conflicting endorsement with index %d: %w",
			ce.EndorserIndex, err)
	}
	if gi.Ban {
		return fmt.Errorf("conflicting endorsement with index %d is made by already banned generator",
			ce.EndorserIndex)
	}
	// Balance rule of the Finality Improvements rules. The balance of a generator below the minimal generating
	// balance is stored as zero (banned generators also have zero balance, but they are rejected above).
	//
	// Scala node exempts from this rule the conflicts already accepted by the liquid block (acceptedConflicts):
	// after a microblock, its NG generator set has dropped the generators of those conflicts, and the next
	// microblock repeats them in the combined voting. Gowaves needs no exemption: it applies a microblock by rolling
	// back the liquid block, which drops the bans it made, and applying the extended block with the combined voting,
	// so the repeated conflicts are validated against the original balances of their generators.
	// Before the rules Scala exempts every conflict listed in the voting, so there is no balance rule at all.
	if gi.Balance == 0 && f.features.newestIsProvenInferenceActivatedAtHeight(blockHeight) {
		return fmt.Errorf("conflicting endorsement with index %d is made by generator with insufficient balance",
			ce.EndorserIndex)
	}
	if ce.EndorserIndex == blockGeneratorIndex {
		return fmt.Errorf("conflicting endorsement with index %d is made by block generator",
			ce.EndorserIndex)
	}
	h := proto.Height(ce.FinalizedBlockHeight)
	if h < 1 || h > votingFinalizedHeight {
		return fmt.Errorf("conflicting endorsement with index %d has finalized height %d "+
			"out of range [1, %d]", ce.EndorserIndex, h, votingFinalizedHeight)
	}
	canonicalID, err := f.finality.canonicalBlockID(h)
	if err != nil {
		return fmt.Errorf("failed to get canonical block for conflicting endorsement "+
			"with index %d: %w", ce.EndorserIndex, err)
	}
	if canonicalID.Equals(ce.FinalizedBlockID) {
		return fmt.Errorf("conflicting endorsement with index %d does not conflict: "+
			"block %s is canonical at height %d", ce.EndorserIndex, canonicalID.String(), h)
	}
	// Check the signature of conflicting endorsement.
	cmb, err := ce.CryptoMessage().Bytes()
	if err != nil {
		return fmt.Errorf("failed to build crypto message for conflicting endorsement "+
			"with index %d: %w", ce.EndorserIndex, err)
	}
	valid, err := bls.Verify(gi.BLSPublicKey, cmb, ce.Signature)
	if err != nil {
		return fmt.Errorf("failed to verify signature of conflicting endorsement "+
			"with index %d: %w", ce.EndorserIndex, err)
	}
	if !valid {
		return fmt.Errorf("invalid signature of conflicting endorsement with index %d",
			ce.EndorserIndex)
	}
	return nil
}
