// The first epoch of a fleet binding, checked before the binding is signed.
// The coordinator takes any epoch after the current one. An epoch number of
// another count, such as the chain's own, then makes a binding that never
// counts, and no other can replace it before it is revoked.

package miner

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/urfoundation/sn/v2026/evmrpc"
	"github.com/urfoundation/sn/v2026/miner/onchain"
	"github.com/urfoundation/sn/v2026/protocol"
	"github.com/urfoundation/sn/v2026/stabi"
)

const (
	// With fewer blocks left before the next epoch, a binding may start with
	// the epoch after it.
	fleetBindingRunwayBlocks = uint64(3_000)

	fleetBindingBlockTime = 12 * time.Second
)

// fleetCoordinatorView reads the coordinator at one block, over the native or
// the EVM endpoint of the chain: both answer eth_call.
type fleetCoordinatorView struct {
	rpc interface {
		CallContext(ctx context.Context, result any, method string, args ...any) error
	}
	coordinator [20]byte
	block       string
}

func (self fleetCoordinatorView) call(ctx context.Context, calldata []byte) ([]byte, error) {
	var result hexutil.Bytes
	err := self.rpc.CallContext(ctx, &result, "eth_call", map[string]any{"to": common.Address(self.coordinator).Hex(), "data": hexutil.Encode(calldata)}, self.block)
	return result, err
}

func (self fleetCoordinatorView) currentEpoch(ctx context.Context) (uint64, error) {
	result, err := self.call(ctx, stCoordinator.PackCurrentEpoch())
	if err != nil {
		return 0, err
	}
	epoch, err := stCoordinator.UnpackCurrentEpoch(result)
	if err != nil {
		return 0, err
	}
	if !epoch.IsUint64() {
		return 0, errors.New("coordinator epoch exceeds uint64")
	}
	return epoch.Uint64(), nil
}

// bindingAt is the client's binding that covers the epoch, nil without one.
func (self fleetCoordinatorView) bindingAt(ctx context.Context, clientId [16]byte, epoch uint64) (*stabi.STCoordinatorBindingRecord, error) {
	return self.binding(ctx, clientId, epoch, epoch)
}

// lastBinding is the client's last binding, whenever it begins, nil without
// one or when it ends before the epoch. The next binding has to begin after it.
func (self fleetCoordinatorView) lastBinding(ctx context.Context, clientId [16]byte, epoch uint64) (*stabi.STCoordinatorBindingRecord, error) {
	return self.binding(ctx, clientId, math.MaxUint64, epoch)
}

// binding is the last of the client's bindings that begin no later than the
// epoch latest, nil when there is none, or it was cleaned or ends before until.
func (self fleetCoordinatorView) binding(ctx context.Context, clientId [16]byte, latest uint64, until uint64) (*stabi.STCoordinatorBindingRecord, error) {
	result, err := self.call(ctx, stCoordinator.PackBindingAt(clientId, new(big.Int).SetUint64(latest)))
	if err != nil {
		return nil, err
	}
	binding, err := stCoordinator.UnpackBindingAt(result)
	if err != nil {
		return nil, err
	}
	if record := binding.Record; record.Generation != 0 && !record.Cleaned && until <= record.ValidToEpoch {
		return &record, nil
	}
	return nil, nil
}

// fleetBindingStarts is what one client's next binding may start with.
type fleetBindingStarts struct {
	// the epoch after the current one
	next uint64
	// next, or the epoch after the bindings the client has from there on
	// without a gap
	start uint64
	// from the head to the first block of next, and of start
	nextBlocks, startBlocks uint64
	// the client's last binding when it begins later than start: no other can
	// be made before it is revoked
	far *stabi.STCoordinatorBindingRecord
}

// refusal says why a binding can't start with the epoch from, nil when it can.
func (self fleetBindingStarts) refusal(from uint64, now time.Time) error {
	if self.far != nil {
		advice := ""
		if self.far.ValidFromEpoch == self.next+1 {
			// made when the next epoch was too close
			advice = "there is nothing more to do; to replace it, "
		}
		return fmt.Errorf(
			"the client already has a binding, which begins with epoch %d: %sfirst revoke it with its own manifest, of generation %d, and --effective_epoch=%d, then publish a manifest of a higher generation and bind with --valid_from_epoch=%d; nothing was signed or sent",
			self.far.ValidFromEpoch, advice, self.far.Generation, self.next, self.start,
		)
	}
	if from == self.start || from == self.next || from == self.next+1 && self.nextBlocks < fleetBindingRunwayBlocks {
		return nil
	}
	startTime := now.Add(time.Duration(self.startBlocks) * fleetBindingBlockTime)
	return fmt.Errorf(
		"--valid_from_epoch=%d is not an epoch this binding can start with: it has to be %d, which begins around %s UTC; nothing was signed or sent",
		from, self.start, startTime.UTC().Format("Jan 2, 2006 15:04"),
	)
}

// readFleetBindingStarts reads the coordinator at one finalized block.
func readFleetBindingStarts(ctx context.Context, client *ethclient.Client, manifest *protocol.FleetManifest, clientId [16]byte) (fleetBindingStarts, error) {
	head, err := onchain.ReadEVMBlockIdentity(ctx, client, big.NewInt(int64(rpc.FinalizedBlockNumber)))
	if err != nil {
		return fleetBindingStarts{}, err
	}
	view := fleetCoordinatorView{rpc: client.Client(), coordinator: manifest.Coordinator, block: hexutil.EncodeUint64(head.Number)}
	blocksTo := func(epoch uint64) (uint64, error) {
		result, err := view.call(ctx, stCoordinator.PackEpochStartBlock(new(big.Int).SetUint64(epoch)))
		if err != nil {
			return 0, err
		}
		block, err := stCoordinator.UnpackEpochStartBlock(result)
		if err != nil {
			return 0, err
		}
		if !block.IsUint64() {
			return 0, errors.New("coordinator epoch start block exceeds uint64")
		}
		return block.Uint64() - min(block.Uint64(), head.Number), nil
	}

	epoch, err := view.currentEpoch(ctx)
	if err != nil {
		return fleetBindingStarts{}, err
	}
	starts := fleetBindingStarts{next: epoch + 1, start: epoch + 1}
	for {
		record, err := view.bindingAt(ctx, clientId, starts.start)
		if err != nil {
			return fleetBindingStarts{}, err
		}
		if record == nil {
			break
		}
		starts.start = record.ValidToEpoch + 1
	}
	if starts.far, err = view.lastBinding(ctx, clientId, starts.start); err != nil {
		return fleetBindingStarts{}, err
	}
	if starts.nextBlocks, err = blocksTo(starts.next); err != nil {
		return fleetBindingStarts{}, err
	}
	starts.startBlocks = starts.nextBlocks
	if starts.start != starts.next {
		starts.startBlocks, err = blocksTo(starts.start)
	}
	return starts, err
}

// checkFleetBindingStart refuses the epoch from as the first of the client's
// next binding when it is neither the next epoch nor right after the bindings
// the client has.
func checkFleetBindingStart(ctx context.Context, client *ethclient.Client, manifest *protocol.FleetManifest, clientId [16]byte, from uint64) error {
	starts, err := readFleetBindingStarts(ctx, client, manifest, clientId)
	if err != nil {
		return fmt.Errorf("read the epochs a fleet binding can start with: %w", err)
	}
	return starts.refusal(from, time.Now())
}

// checkFleetBindingStartAt is checkFleetBindingStart over the first endpoint
// that answers.
func checkFleetBindingStartAt(ctx context.Context, endpoints []string, manifest *protocol.FleetManifest, clientId [16]byte, from uint64) error {
	read := func(endpoint string) (fleetBindingStarts, error) {
		client, err := evmrpc.DialContext(ctx, endpoint)
		if err != nil {
			return fleetBindingStarts{}, err
		}
		defer client.Close()
		return readFleetBindingStarts(ctx, client, manifest, clientId)
	}
	var errs []error
	for _, endpoint := range endpoints {
		starts, err := read(endpoint)
		if err == nil {
			return starts.refusal(from, time.Now())
		}
		errs = append(errs, err)
	}
	return fmt.Errorf("read the epochs a fleet binding can start with: %w", errors.Join(errs...))
}
