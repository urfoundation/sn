package miner

// The udp of a proxy slot (proxy_slot_udp.go): what the slot carries for each
// answer of its proxy, against the local proxy of socks5_test_server_test.go.
// The exit's dials go through connect.ConnectSettings with the slot's proxy and
// the slot's provider dial seam, as the exit nat's do. Addresses are loopback
// and RFC 5737 documentation addresses.

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

type testProxySlotUdpReport struct {
	mode  proxySlotUdpMode
	cause error
	retry time.Duration
}

// The settings of a slot whose check asks a documentation address's resolver,
// which the test proxy answers itself, and checks again only when a test asks.
func testProxySlotUdpSettings() *proxySlotUdpSettings {
	settings := defaultProxySlotUdpSettings()
	settings.ProbeResolverAddrs = []string{"192.0.2.53:53"}
	settings.ReprobeTimeout = time.Hour
	settings.ReprobeMaxTimeout = time.Hour
	return settings
}

func newTestProxySlotUdp(t *testing.T, proxySettings *connect.ProxySettings, settings *proxySlotUdpSettings) (*proxySlotUdp, chan testProxySlotUdpReport) {
	t.Helper()
	reports := make(chan testProxySlotUdpReport, 16)
	slotUdp := newProxySlotUdp(t.Context(), proxySettings, settings, nil, func(mode proxySlotUdpMode, cause error, retry time.Duration) {
		reports <- testProxySlotUdpReport{mode: mode, cause: cause, retry: retry}
	})
	t.Cleanup(slotUdp.close)
	return slotUdp, reports
}

// The exit's dials through the slot: its proxy, and its provider dial seam.
func testProxySlotExitConnectSettings(slotUdp *proxySlotUdp, proxySettings *connect.ProxySettings) *connect.ConnectSettings {
	connectSettings := connect.DefaultConnectSettings()
	connectSettings.ProxySettings = proxySettings
	connectSettings.DialContextSettings = slotUdp.providerDialContextSettings(nil)
	return connectSettings
}

// A tcp listener on loopback that echoes what it reads.
func newTestTcpEcho(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				io.Copy(conn, conn)
			}()
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		<-done
	})
	return listener
}

// Whether a datagram is waiting at `canary`. A datagram sent on loopback is in
// the receiving socket's queue by the time its send returns.
func testUdpCanaryReceived(t *testing.T, canary *net.UDPConn) bool {
	t.Helper()
	if err := canary.SetReadDeadline(time.Now()); err != nil {
		t.Fatal(err)
	}
	_, _, err := canary.ReadFromUDP(make([]byte, 2048))
	return err == nil
}

// A proxy that refuses UDP ASSOCIATE (command not supported) makes the slot tcp
// only: the exit's udp dial is refused as a proxied space's udp without a path,
// nothing reaches the udp destination, from the proxy or from this host, the
// exit's tcp goes through the proxy as before, and the refusal, which holds for
// the proxy, is not asked again.
func TestProxySlotUdpThatTheProxyRefusesIsTcpOnly(t *testing.T) {
	echo := newTestTcpEcho(t)
	socks := newTestSocks5Server(t, testSocks5ServerSettings{
		associateReply: socks5ReplyCommandNotSupported,
		connectTargets: []string{echo.Addr().String()},
	})
	proxySettings := testSocks5ProxySettings(socks, nil)
	slotUdp, reports := newTestProxySlotUdp(t, proxySettings, testProxySlotUdpSettings())
	report := testReceive(t, reports, "the slot's mode")
	var replyErr *socks5ReplyError
	if report.mode != proxySlotUdpTcpOnly || !errors.As(report.cause, &replyErr) || replyErr.Reply != socks5ReplyCommandNotSupported || report.retry != 0 {
		t.Fatalf("report = %+v, expected tcp only for the refusal, not checked again", report)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	connectSettings := testProxySlotExitConnectSettings(slotUdp, proxySettings)
	canary, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer canary.Close()
	if conn, err := connectSettings.DialContext(ctx, "udp", canary.LocalAddr().String()); err == nil {
		conn.Write([]byte("leak"))
		conn.Close()
		t.Fatal("a tcp only slot dialed udp")
	} else if !errors.Is(err, connect.ErrExtenderPacketCarrierUnavailable) {
		t.Fatalf("the udp dial failed with %v, expected the refusal of a proxied space without udp", err)
	}
	if testUdpCanaryReceived(t, canary) {
		t.Fatal("a datagram reached the destination from a tcp only slot")
	}

	conn, err := connectSettings.DialContext(ctx, "tcp", echo.Addr().String())
	if err != nil {
		t.Fatalf("the exit's tcp failed through the proxy: %v", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := conn.Write([]byte("tcp")); err != nil {
		t.Fatal(err)
	}
	echoed := make([]byte, 3)
	if _, err := io.ReadFull(conn, echoed); err != nil || string(echoed) != "tcp" {
		t.Fatalf("echo = %q, %v", echoed, err)
	}
	if requests := drainTestValues(socks.associateRequests); len(requests) != 1 {
		t.Fatalf("the proxy was asked udp associate %d times, expected once", len(requests))
	}
}

// A proxy that accepts UDP ASSOCIATE but whose relay carries nothing leaves the
// slot tcp only: udp needs an answer through the relay, not the reply alone.
// The slot checks again later.
func TestProxySlotUdpWithASilentRelayIsTcpOnly(t *testing.T) {
	socks := newTestSocks5Server(t, testSocks5ServerSettings{silentRelay: true})
	settings := testProxySlotUdpSettings()
	settings.ProbeTimeout = 300 * time.Millisecond
	settings.ProbeResendTimeout = 100 * time.Millisecond
	slotUdp, reports := newTestProxySlotUdp(t, testSocks5ProxySettings(socks, nil), settings)
	report := testReceive(t, reports, "the slot's mode")
	if report.mode != proxySlotUdpTcpOnly || !errors.Is(report.cause, errProxySlotUdpRelaySilent) || report.retry != settings.ReprobeTimeout {
		t.Fatalf("report = %+v, expected tcp only for the silent relay, checked again", report)
	}
	association := testReceive(t, socks.associations, "the check's association")
	datagram := testReceive(t, association.datagrams, "the check's query at the relay")
	if datagram.addrType != 1 || datagram.host != "192.0.2.53" || datagram.port != 53 {
		t.Fatalf("the check sent to %s:%d, expected the resolver", datagram.host, datagram.port)
	}
	if _, err := slotUdp.openPacketConn(t.Context()); !errors.Is(err, connect.ErrExtenderPacketCarrierUnavailable) {
		t.Fatalf("the endpoint of a tcp only slot = %v, expected the refusal", err)
	}
}

// Through a proxy that relays udp, the exit's datagram goes through the relay
// with its socks header, reaches the destination from the relay alone, and its
// answer comes back, only from the destination the exit dialed.
func TestProxySlotUdpCarriesTheExitsUdpThroughTheRelay(t *testing.T) {
	socks := newTestSocks5Server(t, testSocks5ServerSettings{})
	proxySettings := testSocks5ProxySettings(socks, nil)
	slotUdp, reports := newTestProxySlotUdp(t, proxySettings, testProxySlotUdpSettings())
	if report := testReceive(t, reports, "the slot's mode"); report.mode != proxySlotUdpEnabled {
		t.Fatalf("report = %+v, expected udp through the proxy", report)
	}
	// the check's association
	testReceive(t, socks.associations, "the check's association")

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	destination := newTestUdpDestination(t)
	conn, err := testProxySlotExitConnectSettings(slotUdp, proxySettings).DialContext(ctx, "udp", destination.addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := conn.Write([]byte("exit")); err != nil {
		t.Fatal(err)
	}
	association := testReceive(t, socks.associations, "the exit's association")
	datagram := testReceive(t, association.datagrams, "the exit's datagram at the relay")
	if datagram.frag != 0 || datagram.addrType != 1 || datagram.host != "127.0.0.1" || datagram.port != destination.addr().Port || string(datagram.payload) != "exit" {
		t.Fatalf("the relay got % x", datagram.raw)
	}
	if received := destination.next(t); received.from != association.egressAddr().String() {
		t.Fatalf("the destination heard from %s, expected the relay at %s", received.from, association.egressAddr())
	}
	buffer := make([]byte, 64)
	if n, err := conn.Read(buffer); err != nil || string(buffer[:n]) != "answer:exit" {
		t.Fatalf("read %q, %v, expected the destination's answer", buffer[:n], err)
	}
	// another sender's datagram ahead of the next answer: the exit reads the
	// answer alone
	if err := association.sendToClient([]byte{0, 0, 0, 1, 198, 51, 100, 40, 0x14, 0xe9}, []byte("other")); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte("again")); err != nil {
		t.Fatal(err)
	}
	if n, err := conn.Read(buffer); err != nil || string(buffer[:n]) != "answer:again" {
		t.Fatalf("read %q, %v, expected the destination's answer alone", buffer[:n], err)
	}
}

// When the proxy drops one of the slot's associations, the slot fails closed:
// that endpoint's read fails, the slot is tcp only at once, so its endpoint is
// refused, every other association of the slot is closed, and nothing more is
// sent. The slot checks again later.
func TestProxySlotUdpFailsClosedWhenTheProxyDropsAnAssociation(t *testing.T) {
	socks := newTestSocks5Server(t, testSocks5ServerSettings{})
	settings := testProxySlotUdpSettings()
	slotUdp, reports := newTestProxySlotUdp(t, testSocks5ProxySettings(socks, nil), settings)
	if report := testReceive(t, reports, "the slot's mode"); report.mode != proxySlotUdpEnabled {
		t.Fatalf("report = %+v, expected udp through the proxy", report)
	}
	testReceive(t, socks.associations, "the check's association")

	destination := newTestUdpDestination(t)
	first, err := slotUdp.openPacketConn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := slotUdp.openPacketConn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	first.SetDeadline(time.Now().Add(20 * time.Second))
	second.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := first.WriteTo([]byte("first"), destination.addr()); err != nil {
		t.Fatal(err)
	}
	firstAssociation := testReceive(t, socks.associations, "the first association")
	if _, err := second.WriteTo([]byte("second"), destination.addr()); err != nil {
		t.Fatal(err)
	}
	secondAssociation := testReceive(t, socks.associations, "the second association")
	destination.next(t)
	destination.next(t)

	firstAssociation.dropControl()
	buffer := make([]byte, 64)
	for {
		// the answer may be read before the end
		if _, _, err := first.ReadFrom(buffer); err != nil {
			break
		}
	}
	if _, err := slotUdp.openPacketConn(t.Context()); !errors.Is(err, connect.ErrExtenderPacketCarrierUnavailable) {
		t.Fatalf("the endpoint after the drop = %v, expected the refusal", err)
	}
	select {
	case <-secondAssociation.done:
	case <-time.After(20 * time.Second):
		t.Fatal("the slot's other association stayed open")
	}
	if _, err := second.WriteTo([]byte("after"), destination.addr()); err == nil {
		t.Fatal("the other association went on past the drop")
	}
	report := testReceive(t, reports, "the slot's mode after the drop")
	if report.mode != proxySlotUdpTcpOnly || !errors.Is(report.cause, errSocks5UdpAssociationDropped) || report.retry != settings.ReprobeTimeout {
		t.Fatalf("report = %+v, expected tcp only for the drop, checked again", report)
	}
	for _, datagram := range drainTestValues(destination.received) {
		if string(datagram.payload) == "after" {
			t.Fatal("a datagram reached the destination after the drop")
		}
	}
}

// After a drop, the slot carries udp again once its proxy passes the check
// again.
func TestProxySlotUdpCarriesUdpAgainAfterTheCheckPasses(t *testing.T) {
	socks := newTestSocks5Server(t, testSocks5ServerSettings{})
	settings := testProxySlotUdpSettings()
	settings.ReprobeTimeout = time.Millisecond
	slotUdp, reports := newTestProxySlotUdp(t, testSocks5ProxySettings(socks, nil), settings)
	if report := testReceive(t, reports, "the slot's mode"); report.mode != proxySlotUdpEnabled {
		t.Fatalf("report = %+v, expected udp through the proxy", report)
	}
	testReceive(t, socks.associations, "the check's association")
	destination := newTestUdpDestination(t)
	packetConn, err := slotUdp.openPacketConn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer packetConn.Close()
	packetConn.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := packetConn.WriteTo([]byte("before"), destination.addr()); err != nil {
		t.Fatal(err)
	}
	testReceive(t, socks.associations, "the association").dropControl()
	if report := testReceive(t, reports, "the slot's mode after the drop"); report.mode != proxySlotUdpTcpOnly {
		t.Fatalf("report = %+v, expected tcp only", report)
	}
	if report := testReceive(t, reports, "the slot's mode after the next check"); report.mode != proxySlotUdpEnabled {
		t.Fatalf("report = %+v, expected udp through the proxy again", report)
	}
	again, err := slotUdp.openPacketConn(t.Context())
	if err != nil {
		t.Fatalf("the endpoint after the check passed again = %v", err)
	}
	defer again.Close()
	again.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := again.WriteTo([]byte("again"), destination.addr()); err != nil {
		t.Fatal(err)
	}
	for {
		if received := destination.next(t); string(received.payload) == "again" {
			break
		}
	}
}
