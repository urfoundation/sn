// The first epoch of a fleet binding, checked before the binding is signed.
// The coordinator takes any epoch after the current one. An epoch number of
// another count, such as the chain's own, then makes a binding that never
// counts, and no other can replace it before it is revoked.

package miner

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/urfoundation/sn/evmrpc"
	"github.com/urfoundation/sn/miner/onchain"
	"github.com/urfoundation/sn/protocol"
)

const (
	// With fewer blocks left before the next epoch, a binding may start with
	// the epoch after it.
	fleetBindingRunwayBlocks = uint64(3_000)

	fleetBindingBlockTime = 12 * time.Second
)

// fleetBindingStarts is what one client's next binding may start with.
type fleetBindingStarts struct {
	// the epoch after the current one
	next uint64
	// next, or the epoch after the bindings the client has from there on
	// without a gap
	start uint64
	// from the head to the first block of next, and of start
	nextBlocks, startBlocks uint64
}

// refusal says why a binding can't start with the epoch from, nil when it can.
func (self fleetBindingStarts) refusal(from uint64, now time.Time) error {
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
	view := func(calldata []byte) ([]byte, error) {
		var result hexutil.Bytes
		err := client.Client().CallContext(ctx, &result, "eth_call", map[string]any{"to": common.Address(manifest.Coordinator).Hex(), "data": hexutil.Encode(calldata)}, hexutil.EncodeUint64(head.Number))
		return result, err
	}
	blocksTo := func(epoch uint64) (uint64, error) {
		result, err := view(stCoordinator.PackEpochStartBlock(new(big.Int).SetUint64(epoch)))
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

	result, err := view(stCoordinator.PackCurrentEpoch())
	if err != nil {
		return fleetBindingStarts{}, err
	}
	epoch, err := stCoordinator.UnpackCurrentEpoch(result)
	if err != nil {
		return fleetBindingStarts{}, err
	}
	if !epoch.IsUint64() {
		return fleetBindingStarts{}, errors.New("coordinator epoch exceeds uint64")
	}
	starts := fleetBindingStarts{next: epoch.Uint64() + 1, start: epoch.Uint64() + 1}
	for {
		result, err := view(stCoordinator.PackBindingAt(clientId, new(big.Int).SetUint64(starts.start)))
		if err != nil {
			return fleetBindingStarts{}, err
		}
		binding, err := stCoordinator.UnpackBindingAt(result)
		if err != nil {
			return fleetBindingStarts{}, err
		}
		// Record is the last binding from the epoch or before it, also one that ended
		if record := binding.Record; record.Generation == 0 || record.Cleaned || record.ValidToEpoch < starts.start {
			break
		}
		starts.start = binding.Record.ValidToEpoch + 1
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
