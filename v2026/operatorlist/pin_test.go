package operatorlist

import (
	"errors"
	"os"
	"testing"
)

func TestCheckPinPinsAtFirstUseAndMovesOnlyBySignedList(t *testing.T) {
	base := t.TempDir()
	first := Operator{Domain: "operator-one.example", ApiUrl: "https://api.operator-one.example", ConnectUrl: "wss://connect.operator-one.example"}
	if previous, err := CheckPin(base, first, false); err != nil || previous != nil {
		t.Fatalf("first use did not pin: %+v %v", previous, err)
	}
	if info, err := os.Stat(PinPath(base, first.Domain)); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("pin is not private: %v %v", info, err)
	}
	if previous, err := CheckPin(base, first, false); err != nil || previous != nil {
		t.Fatalf("pinned endpoints refused: %+v %v", previous, err)
	}

	moved := first
	moved.ApiUrl = "https://api2.operator-one.example"
	if _, err := CheckPin(base, moved, false); !errors.Is(err, ErrEndpointsMoved) {
		t.Fatalf("an unsigned list moved the endpoints: %v", err)
	}
	if previous, err := CheckPin(base, first, false); err != nil || previous != nil {
		t.Fatalf("a refused move changed the pin: %+v %v", previous, err)
	}

	previous, err := CheckPin(base, moved, true)
	if err != nil || previous == nil || *previous != first {
		t.Fatalf("a signed list did not move the endpoints: %+v %v", previous, err)
	}
	if _, err := CheckPin(base, first, false); !errors.Is(err, ErrEndpointsMoved) {
		t.Fatalf("the signed move was not pinned: %v", err)
	}
}

// The endpoints a client sends an operator's credentials to are the pinned ones, and
// reading them moves and repairs nothing.
func TestPinnedEndpointsReadsTheRetainedPin(t *testing.T) {
	base := t.TempDir()
	operator := Operator{Domain: "operator-one.example", ApiUrl: "https://api.operator-one.example", ConnectUrl: "wss://connect.operator-one.example"}
	directory := DomainStateDir(base, operator.Domain)
	if _, _, err := PinnedEndpoints(directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an operator never pinned: %v", err)
	}
	if _, err := CheckPin(base, operator, false); err != nil {
		t.Fatal(err)
	}
	if apiUrl, connectUrl, err := PinnedEndpoints(directory); err != nil || apiUrl != operator.ApiUrl || connectUrl != operator.ConnectUrl {
		t.Fatalf("pinned %q %q: %v", apiUrl, connectUrl, err)
	}
	if err := os.WriteFile(PinPath(base, operator.Domain), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if apiUrl, connectUrl, err := PinnedEndpoints(directory); err == nil {
		t.Fatalf("an unreadable pin answered %q %q", apiUrl, connectUrl)
	}
	if raw, err := os.ReadFile(PinPath(base, operator.Domain)); err != nil || string(raw) != "{}" {
		t.Fatalf("reading changed the pin: %q %v", raw, err)
	}
}

func TestCheckPinRepairsAnUnreadablePinOnlyBySignedList(t *testing.T) {
	base := t.TempDir()
	operator := Operator{Domain: "operator-one.example", ApiUrl: "https://api.operator-one.example", ConnectUrl: "wss://connect.operator-one.example"}
	if _, err := CheckPin(base, operator, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(PinPath(base, operator.Domain), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckPin(base, operator, false); err == nil {
		t.Fatal("an unreadable pin passed an unsigned list")
	}
	if _, err := CheckPin(base, operator, true); err != nil {
		t.Fatalf("a signed list did not pin again: %v", err)
	}
	if _, err := CheckPin(base, operator, false); err != nil {
		t.Fatalf("the repaired pin refused its endpoints: %v", err)
	}
}
