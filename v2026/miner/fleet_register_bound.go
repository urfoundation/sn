// The devices of a fleet that are bound to another hotkey, looked up before
// the fleet's hotkey is registered. The burn isn't refunded, and the new hotkey
// can't bind such a device before its binding has ended or is revoked.

package miner

import (
	"context"
	"fmt"
	"io"

	"github.com/urfoundation/sn/v2026/crv4"
	"github.com/urfoundation/sn/v2026/protocol"
	"github.com/urfoundation/sn/v2026/stabi"
)

// fleetBoundMember is a member of the fleet with a binding to another hotkey.
type fleetBoundMember struct {
	clientId [16]byte
	binding  stabi.STCoordinatorBindingRecord
}

// readFleetBoundMembers is the manifest's members whose binding to another
// hotkey lasts into the next epoch or is still to begin.
func readFleetBoundMembers(ctx context.Context, view fleetCoordinatorView, manifest *protocol.FleetManifest) ([]fleetBoundMember, error) {
	epoch, err := view.currentEpoch(ctx)
	if err != nil {
		return nil, err
	}
	members := []fleetBoundMember{}
	for _, member := range manifest.Members {
		binding, err := view.lastBinding(ctx, member.ClientID, epoch+1)
		if err != nil {
			return nil, err
		}
		if binding != nil && binding.Hotkey != manifest.Hotkey {
			members = append(members, fleetBoundMember{clientId: member.ClientID, binding: *binding})
		}
	}
	return members, nil
}

// fleetRegisterAdmission warns when a member of the fleet is bound to another
// hotkey, or when that can't be read. A dry run goes on to its quote; apply is
// refused unless anyway is set.
func fleetRegisterAdmission(chain *crv4.Chain, manifest *protocol.FleetManifest, apply bool, anyway bool, output io.Writer) func(context.Context) error {
	return func(ctx context.Context) error {
		readCtx, cancel := context.WithTimeout(ctx, fleetNativeEndpointTimeout)
		defer cancel()
		view := fleetCoordinatorView{rpc: chain.API.Client, coordinator: manifest.Coordinator, block: "finalized"}
		reason := ""
		members, err := readFleetBoundMembers(readCtx, view, manifest)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			reason = "whether a device of this fleet already has a binding couldn't be checked"
			fmt.Fprintf(output, "warning: couldn't check whether a device of this fleet already has a binding (%v). Look at the Top 200 page before you pay: the burn isn't refunded.\n", err)
		} else if 0 < len(members) {
			reason = "a device of this fleet already has a binding to another hotkey"
			fmt.Fprintf(output, "warning: %d of this fleet's %d devices already have a binding to another hotkey:\n", len(members), len(manifest.Members))
			for _, member := range members {
				fmt.Fprintf(output, "  client 0x%x: hotkey 0x%x, epochs %d to %d\n", member.clientId, member.binding.Hotkey, member.binding.ValidFromEpoch, member.binding.ValidToEpoch)
			}
			fmt.Fprintln(output, "Registering this hotkey costs the burn again, which isn't refunded, and it can't bind these devices until their bindings end or are revoked.")
		}
		if reason != "" && apply && !anyway {
			return fmt.Errorf("%s; nothing was signed or sent; to register this hotkey all the same, add --register-anyway", reason)
		}
		return nil
	}
}
