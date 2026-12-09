//go:build linux || darwin

// The udp of a proxy slot's exit, through the actual provider run (owner
// 2026-12-09: "Add socks upd assocaite to the miner where the proxy supports
// it"). The slot's proxy is a local socks5 proxy with a udp relay; the run's
// tcp, its sign-in and registration included, goes through the proxy's
// CONNECT, as in production, and the slot stops before its device. The exit is
// a nat built as the sdk builds the device's (applyProviderExitEgress): the
// slot's proxy, and the device's provider dial seam that the run hands the
// device.
//
// It uses nothing new of the miner's, so it runs against a miner without proxy
// slot udp too, where it fails: the slot never asks its proxy for udp, and the
// exit refuses every datagram.
package miner

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/proxy"

	"github.com/urnetwork/connect/v2026"
	coreprotocol "github.com/urnetwork/connect/v2026/protocol"
	"github.com/urnetwork/sdk/v2026"
)

// Root cause of proxy slots without udp: the miner supplied no packet endpoint
// for a proxy slot, so connect refused every udp dial of the slot's exit (a
// proxied space sends udp only through its owner's endpoint), and the slot
// failed the network's udp checks. With a proxy that supports UDP ASSOCIATE,
// the slot checks the relay, and the exit's datagram -- the size of a quic
// initial, as the network's http/3 check sends -- goes through the relay with
// its socks header, reaches the destination from the relay alone, and its
// answer comes back to the exit's source. The slot's credentials authenticate
// its udp as they do its tcp.
func TestProviderProxySlotExitUdpGoesThroughTheProxyRelay(t *testing.T) {
	fixture := newProviderRegistrationFixture(t)
	auth := &proxy.Auth{User: "slot-user", Password: "slot-password"}
	socks := newTestSocks5Server(t, testSocks5ServerSettings{
		auth:           auth,
		connectTargets: []string{fixture.server.Listener.Addr().String()},
	})
	member := &connect.ProxySettings{Network: "tcp", Address: socks.address(), Auth: auth}
	settings := fixture.settings(true, member)
	// the production egress: everything of the slot through its proxy
	settings.testEgressDialer = nil
	destination := newTestUdpDestination(t)

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	var stateLock sync.Mutex
	var checkErr error
	reached := false
	stop := errors.New("synthetic stop before the provider device")
	hooks := providerRegistrationHooks{beforeDevice: func(slot string, deviceSettings *sdk.DeviceLocalSettings) error {
		err := testProxySlotExitUdp(ctx, socks, member, settings.testEgressDialer, deviceSettings, destination)
		stateLock.Lock()
		defer stateLock.Unlock()
		reached = true
		checkErr = err
		return stop
	}}
	if err := settings.run(context.WithValue(ctx, providerRegistrationHooksKey{}, hooks), &providerRefusedWriter{}); !errors.Is(err, stop) {
		t.Fatal("the proxy slot did not reach its device", err)
	}
	stateLock.Lock()
	defer stateLock.Unlock()
	if !reached {
		t.Fatal("the proxy slot did not reach its device")
	}
	if checkErr != nil {
		t.Fatal(checkErr)
	}
	for _, offered := range drainTestValues(socks.auths) {
		if offered != [2]string{auth.User, auth.Password} {
			t.Fatalf("the proxy was offered %q, expected the slot's credentials", offered)
		}
	}
}

// The slot's udp check, then one datagram of the exit and its answer. Runs on
// the slot's goroutine, so it returns what failed rather than failing the test.
func testProxySlotExitUdp(
	ctx context.Context,
	socks *testSocks5Server,
	member *connect.ProxySettings,
	spaceDialContextSettings *connect.DialContextSettings,
	deviceSettings *sdk.DeviceLocalSettings,
	destination *testUdpDestination,
) error {
	waitCtx, waitCancel := context.WithTimeout(ctx, 20*time.Second)
	defer waitCancel()

	// the exit as the sdk builds it: the device's provider dial seam, or the
	// space's seam without one, which is the run's test egress dialer
	exitDialContextSettings := deviceSettings.ProviderDialContextSettings
	if exitDialContextSettings == nil {
		exitDialContextSettings = spaceDialContextSettings
	}
	if exitDialContextSettings != nil && exitDialContextSettings.PacketConnFactory != nil {
		// the check: an association that asks a resolver through the relay,
		// and closes once the slot carries udp
		var probeAssociation *testSocks5Association
		select {
		case probeAssociation = <-socks.associations:
		case <-waitCtx.Done():
			return errors.New("the proxy slot never asked its proxy for a udp association")
		}
		select {
		case <-probeAssociation.done:
		case <-waitCtx.Done():
			return errors.New("the proxy slot's udp check never ended")
		}
		askedResolver := false
		for _, datagram := range drainTestValues(probeAssociation.datagrams) {
			if datagram.port == 53 {
				askedResolver = true
			}
		}
		if !askedResolver {
			return errors.New("the proxy slot's udp check asked no resolver through the relay")
		}
	}

	natSettings := connect.DefaultProviderLocalUserNatSettingsWithMemoryTarget(64 * 1024 * 1024)
	natSettings.TcpBufferSettings.ProxySettings = member
	natSettings.TcpBufferSettings.DialContextSettings = exitDialContextSettings
	natSettings.UdpBufferSettings.ProxySettings = member
	natSettings.UdpBufferSettings.DialContextSettings = exitDialContextSettings
	nat := connect.NewLocalUserNat(waitCtx, "proxy slot exit", natSettings)
	defer nat.Close()
	returned := make(chan []byte, 16)
	unsubscribe := nat.AddReceivePacketCallback(func(source connect.TransferPath, provideMode coreprotocol.ProvideMode, ipPath *connect.IpPath, packet []byte) {
		select {
		case returned <- append([]byte(nil), packet...):
		default:
		}
	})
	defer unsubscribe()

	// the least a quic initial carries; its answer stays within the nat's mtu
	payload := bytes.Repeat([]byte("initial "), 200)[:1200]
	sourceIp := netip.MustParseAddr("198.51.100.1")
	sourcePort := 40001
	destinationIp := netip.MustParseAddr("127.0.0.1")
	destinationPort := destination.addr().Port
	// network mode, whose exit dials a loopback destination: a public exit
	// refuses one before the dial
	if !nat.SendPacket(connect.SourceId(connect.NewId()), coreprotocol.ProvideMode_Network, testUdp4Packet(sourceIp, sourcePort, destinationIp, destinationPort, payload), -1) {
		return errors.New("the exit did not queue the datagram")
	}

	var exitAssociation *testSocks5Association
	select {
	case exitAssociation = <-socks.associations:
	case packet := <-returned:
		return fmt.Errorf("the exit refused its udp flow, answering with % x", packet[:min(len(packet), 28)])
	case <-waitCtx.Done():
		return errors.New("the exit's udp never reached the proxy")
	}
	var datagram testSocks5Datagram
	select {
	case datagram = <-exitAssociation.datagrams:
	case <-waitCtx.Done():
		return errors.New("the exit's datagram never reached the relay")
	}
	expectedHeader := binary.BigEndian.AppendUint16([]byte{0, 0, 0, 1, 127, 0, 0, 1}, uint16(destinationPort))
	if !bytes.Equal(datagram.header, expectedHeader) || !bytes.Equal(datagram.payload, payload) {
		return fmt.Errorf("the relay got header % x with %d bytes, expected header % x with the exit's %d", datagram.header, len(datagram.payload), expectedHeader, len(payload))
	}

	var received testUdpDatagram
	select {
	case received = <-destination.received:
	case <-waitCtx.Done():
		return errors.New("the exit's datagram never reached its destination")
	}
	if received.from != exitAssociation.egressAddr().String() || !bytes.Equal(received.payload, payload) {
		return fmt.Errorf("the destination got %d bytes from %s, expected the exit's from the relay at %s", len(received.payload), received.from, exitAssociation.egressAddr())
	}

	var answer []byte
	select {
	case answer = <-returned:
	case <-waitCtx.Done():
		return errors.New("the destination's answer never came back through the exit")
	}
	answerSource, answerDestination, answerPayload, ok := parseTestUdp4Packet(answer)
	if !ok {
		return fmt.Errorf("the exit returned no udp datagram: % x", answer[:min(len(answer), 28)])
	}
	if answerSource != netip.AddrPortFrom(destinationIp, uint16(destinationPort)) || answerDestination != netip.AddrPortFrom(sourceIp, uint16(sourcePort)) || !bytes.Equal(answerPayload, append([]byte("answer:"), payload...)) {
		return fmt.Errorf("the exit returned %d bytes from %s to %s, expected the destination's answer to the exit's source", len(answerPayload), answerSource, answerDestination)
	}

	// nothing reached the destination but through the relay
	for _, other := range drainTestValues(destination.received) {
		if other.from != exitAssociation.egressAddr().String() {
			return fmt.Errorf("a datagram reached the destination from %s, outside the proxy", other.from)
		}
	}
	return nil
}

// What `values` holds now, without waiting.
func drainTestValues[T any](values <-chan T) []T {
	drained := []T{}
	for {
		select {
		case value := <-values:
			drained = append(drained, value)
		default:
			return drained
		}
	}
}

// One ipv4 udp datagram with its checksums, as a tunnel delivers it.
func testUdp4Packet(sourceIp netip.Addr, sourcePort int, destinationIp netip.Addr, destinationPort int, payload []byte) []byte {
	source := sourceIp.As4()
	destination := destinationIp.As4()
	udpByteCount := 8 + len(payload)
	packet := make([]byte, 20+udpByteCount)
	packet[0] = 0x45
	binary.BigEndian.PutUint16(packet[2:], uint16(len(packet)))
	packet[8] = 64
	packet[9] = 17
	copy(packet[12:16], source[:])
	copy(packet[16:20], destination[:])
	binary.BigEndian.PutUint16(packet[10:], testInternetChecksum(packet[:20], 0))
	udp := packet[20:]
	binary.BigEndian.PutUint16(udp[0:], uint16(sourcePort))
	binary.BigEndian.PutUint16(udp[2:], uint16(destinationPort))
	binary.BigEndian.PutUint16(udp[4:], uint16(udpByteCount))
	copy(udp[8:], payload)
	// the pseudo header: the addresses, the protocol and the length
	pseudoSum := uint32(17 + udpByteCount)
	for i := 0; i < 4; i += 2 {
		pseudoSum += uint32(binary.BigEndian.Uint16(source[i:])) + uint32(binary.BigEndian.Uint16(destination[i:]))
	}
	checksum := testInternetChecksum(udp, pseudoSum)
	if checksum == 0 {
		checksum = 0xffff
	}
	binary.BigEndian.PutUint16(udp[6:], checksum)
	return packet
}

func testInternetChecksum(b []byte, sum uint32) uint16 {
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(b[i:]))
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for 0xffff < sum {
		sum = (sum >> 16) + (sum & 0xffff)
	}
	return ^uint16(sum)
}

// The source, destination and payload of an ipv4 udp datagram.
func parseTestUdp4Packet(packet []byte) (netip.AddrPort, netip.AddrPort, []byte, bool) {
	if len(packet) < 20 || packet[0]>>4 != 4 || packet[9] != 17 {
		return netip.AddrPort{}, netip.AddrPort{}, nil, false
	}
	headerByteCount := int(packet[0]&0x0f) * 4
	if len(packet) < headerByteCount+8 {
		return netip.AddrPort{}, netip.AddrPort{}, nil, false
	}
	udp := packet[headerByteCount:]
	source := netip.AddrPortFrom(netip.AddrFrom4([4]byte(packet[12:16])), binary.BigEndian.Uint16(udp[0:]))
	destination := netip.AddrPortFrom(netip.AddrFrom4([4]byte(packet[16:20])), binary.BigEndian.Uint16(udp[2:]))
	return source, destination, udp[8:], true
}
