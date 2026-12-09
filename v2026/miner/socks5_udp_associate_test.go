package miner

// The socks5 udp endpoint (socks5_udp_associate.go) against the local proxy of
// socks5_test_server_test.go. Addresses are loopback, RFC 5737 / RFC 3849
// documentation addresses, and .example names, which never resolve.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"

	"golang.org/x/net/proxy"

	"github.com/urnetwork/connect/v2026"
)

func testSocks5ProxySettings(socks *testSocks5Server, auth *proxy.Auth) *connect.ProxySettings {
	return &connect.ProxySettings{Network: "tcp", Address: socks.address(), Auth: auth}
}

// A net.Addr that only names itself, as a caller's own address type does.
type testNamedAddr string

func (self testNamedAddr) Network() string {
	return "udp"
}

func (self testNamedAddr) String() string {
	return string(self)
}

// The association asks UDP ASSOCIATE from the zero address, finds a relay the
// proxy named by the unspecified address at the proxy's own address, and
// carries each datagram with its socks header: the destination as ATYP 1 or 4,
// an ipv4-mapped address as ipv4. The destination sees the relay alone, and its
// answer is read back with the destination as its sender.
func TestSocks5UdpAssociateCarriesDatagramsWithTheirHeaders(t *testing.T) {
	socks := newTestSocks5Server(t, testSocks5ServerSettings{unspecifiedRelay: true})
	destination := newTestUdpDestination(t)
	packetConn := newSocks5UdpPacketConn(t.Context(), testSocks5ProxySettings(socks, nil), defaultSocks5UdpAssociateSettings(), nil, nil)
	defer packetConn.Close()
	// a deadlock backstop
	packetConn.SetDeadline(time.Now().Add(20 * time.Second))

	if _, err := packetConn.WriteTo([]byte("probe"), destination.addr()); err != nil {
		t.Fatal(err)
	}
	request := testReceive(t, socks.associateRequests, "the udp associate request")
	if !bytes.Equal(request, []byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}) {
		t.Fatalf("request = % x, expected udp associate from the zero address", request)
	}
	association := testReceive(t, socks.associations, "the association")
	datagram := testReceive(t, association.datagrams, "the datagram at the relay")
	expectedHeader := binary.BigEndian.AppendUint16([]byte{0, 0, 0, 1, 127, 0, 0, 1}, uint16(destination.addr().Port))
	if !bytes.Equal(datagram.header, expectedHeader) || string(datagram.payload) != "probe" {
		t.Fatalf("the relay got % x, expected header % x and the payload", datagram.raw, expectedHeader)
	}
	received := destination.next(t)
	if received.from != association.egressAddr().String() {
		t.Fatalf("the destination heard from %s, expected the relay at %s", received.from, association.egressAddr())
	}
	buffer := make([]byte, 64)
	n, from, err := packetConn.ReadFrom(buffer)
	if err != nil {
		t.Fatal(err)
	}
	if string(buffer[:n]) != "answer:probe" || from.String() != destination.addr().String() {
		t.Fatalf("read %q from %s, expected the answer from %s", buffer[:n], from, destination.addr())
	}

	if _, err := packetConn.WriteTo([]byte("six"), &net.UDPAddr{IP: net.ParseIP("2001:db8::7"), Port: 5353}); err != nil {
		t.Fatal(err)
	}
	datagram = testReceive(t, association.datagrams, "the ipv6 datagram at the relay")
	expectedHeader = append([]byte{0, 0, 0, 4}, net.ParseIP("2001:db8::7").To16()...)
	expectedHeader = binary.BigEndian.AppendUint16(expectedHeader, 5353)
	if !bytes.Equal(datagram.header, expectedHeader) || string(datagram.payload) != "six" {
		t.Fatalf("the relay got % x, expected header % x", datagram.raw, expectedHeader)
	}

	if _, err := packetConn.WriteTo([]byte("mapped"), &net.UDPAddr{IP: net.ParseIP("::ffff:198.51.100.9"), Port: 5353}); err != nil {
		t.Fatal(err)
	}
	datagram = testReceive(t, association.datagrams, "the mapped datagram at the relay")
	expectedHeader = binary.BigEndian.AppendUint16([]byte{0, 0, 0, 1, 198, 51, 100, 9}, 5353)
	if !bytes.Equal(datagram.header, expectedHeader) {
		t.Fatalf("the relay got % x, expected header % x", datagram.raw, expectedHeader)
	}
}

// A destination given by name goes as a domain (ATYP 3) for the proxy to
// resolve, whether the address is the endpoint's own type or any address that
// names itself; an answer the proxy names by the domain is read back from it.
// A .example name never resolves, so a lookup on this host would fail the write.
func TestSocks5UdpAssociateSendsNamesForTheProxyToResolve(t *testing.T) {
	destination := newTestUdpDestination(t)
	socks := newTestSocks5Server(t, testSocks5ServerSettings{domainTargets: map[string]string{"udp-target.example": destination.addr().String()}})
	packetConn := newSocks5UdpPacketConn(t.Context(), testSocks5ProxySettings(socks, nil), defaultSocks5UdpAssociateSettings(), nil, nil)
	defer packetConn.Close()
	packetConn.SetDeadline(time.Now().Add(20 * time.Second))

	expectedHeader := append([]byte{0, 0, 0, 3, byte(len("udp-target.example"))}, "udp-target.example"...)
	expectedHeader = binary.BigEndian.AppendUint16(expectedHeader, 5300)
	for _, addr := range []net.Addr{&socks5UdpDomainAddr{Host: "udp-target.example", Port: 5300}, testNamedAddr("udp-target.example:5300")} {
		if _, err := packetConn.WriteTo([]byte("named"), addr); err != nil {
			t.Fatalf("%s: %v", addr, err)
		}
	}
	association := testReceive(t, socks.associations, "the association")
	for range 2 {
		datagram := testReceive(t, association.datagrams, "the named datagram at the relay")
		if !bytes.Equal(datagram.header, expectedHeader) || string(datagram.payload) != "named" {
			t.Fatalf("the relay got % x, expected header % x", datagram.raw, expectedHeader)
		}
		if received := destination.next(t); received.from != association.egressAddr().String() {
			t.Fatalf("the destination heard from %s, expected the relay", received.from)
		}
		buffer := make([]byte, 64)
		n, from, err := packetConn.ReadFrom(buffer)
		if err != nil {
			t.Fatal(err)
		}
		domainAddr, ok := from.(*socks5UdpDomainAddr)
		if string(buffer[:n]) != "answer:named" || !ok || *domainAddr != (socks5UdpDomainAddr{Host: "udp-target.example", Port: 5300}) {
			t.Fatalf("read %q from %v, expected the answer from the name", buffer[:n], from)
		}
	}
}

// A fragment from the relay is dropped, and so is a datagram from any sender
// but the relay; the whole datagram after them is read.
func TestSocks5UdpAssociateDropsFragmentsAndOtherSenders(t *testing.T) {
	socks := newTestSocks5Server(t, testSocks5ServerSettings{})
	destination := newTestUdpDestination(t)
	packetConn := newSocks5UdpPacketConn(t.Context(), testSocks5ProxySettings(socks, nil), defaultSocks5UdpAssociateSettings(), nil, nil)
	defer packetConn.Close()
	packetConn.SetDeadline(time.Now().Add(20 * time.Second))

	if _, err := packetConn.WriteTo([]byte("first"), destination.addr()); err != nil {
		t.Fatal(err)
	}
	association := testReceive(t, socks.associations, "the association")
	testReceive(t, association.datagrams, "the datagram at the relay")
	buffer := make([]byte, 64)
	if n, _, err := packetConn.ReadFrom(buffer); err != nil || string(buffer[:n]) != "answer:first" {
		t.Fatalf("read %q, %v, expected the answer", buffer[:n], err)
	}

	header := binary.BigEndian.AppendUint16([]byte{0, 0, 0, 1, 198, 51, 100, 20}, 5353)
	fragmentHeader := append([]byte(nil), header...)
	fragmentHeader[2] = 1
	if err := association.sendToClient(fragmentHeader, []byte("fragment")); err != nil {
		t.Fatal(err)
	}
	stranger, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer stranger.Close()
	if _, err := stranger.WriteToUDP(append(append([]byte(nil), header...), "stranger"...), association.client()); err != nil {
		t.Fatal(err)
	}
	if err := association.sendToClient(header, []byte("whole")); err != nil {
		t.Fatal(err)
	}
	n, from, err := packetConn.ReadFrom(buffer)
	if err != nil {
		t.Fatal(err)
	}
	if string(buffer[:n]) != "whole" || from.String() != "198.51.100.20:5353" {
		t.Fatalf("read %q from %s, expected the whole datagram", buffer[:n], from)
	}
}

// The slot's credentials authenticate the association (RFC 1929). The wrong
// password, and no credentials where the proxy requires them, are refusals
// that hold for the proxy settings.
func TestSocks5UdpAssociateAuthenticates(t *testing.T) {
	auth := &proxy.Auth{User: "associate-user", Password: "associate-password"}
	socks := newTestSocks5Server(t, testSocks5ServerSettings{auth: auth})
	destination := newTestUdpDestination(t)
	packetConn := newSocks5UdpPacketConn(t.Context(), testSocks5ProxySettings(socks, auth), defaultSocks5UdpAssociateSettings(), nil, nil)
	defer packetConn.Close()
	packetConn.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := packetConn.WriteTo([]byte("authenticated"), destination.addr()); err != nil {
		t.Fatal(err)
	}
	if offered := testReceive(t, socks.auths, "the credentials"); offered != [2]string{auth.User, auth.Password} {
		t.Fatalf("the proxy was offered %q", offered)
	}
	if received := destination.next(t); string(received.payload) != "authenticated" {
		t.Fatalf("the destination got %q", received.payload)
	}

	for _, c := range []struct {
		auth     *proxy.Auth
		expected error
	}{
		{auth: &proxy.Auth{User: auth.User, Password: "another-password"}, expected: errSocks5AuthRejected},
		{auth: nil, expected: errSocks5NoAcceptableMethod},
	} {
		refused := newSocks5UdpPacketConn(t.Context(), testSocks5ProxySettings(socks, c.auth), defaultSocks5UdpAssociateSettings(), nil, nil)
		_, err := refused.WriteTo([]byte("refused"), destination.addr())
		refused.Close()
		if !errors.Is(err, c.expected) || !socks5UdpRefusalHolds(err) {
			t.Fatalf("the write failed with %v, expected %v, a refusal that holds", err, c.expected)
		}
	}
}

// A proxy's refusal of UDP ASSOCIATE fails the endpoint's first use with the
// reply; command not supported is a refusal that holds, a general failure is
// not.
func TestSocks5UdpAssociateRefusalIsTheReply(t *testing.T) {
	for _, c := range []struct {
		reply byte
		holds bool
	}{
		{reply: socks5ReplyCommandNotSupported, holds: true},
		{reply: 0x01, holds: false},
	} {
		socks := newTestSocks5Server(t, testSocks5ServerSettings{associateReply: c.reply})
		packetConn := newSocks5UdpPacketConn(t.Context(), testSocks5ProxySettings(socks, nil), defaultSocks5UdpAssociateSettings(), nil, nil)
		_, err := packetConn.WriteTo([]byte("refused"), &net.UDPAddr{IP: net.ParseIP("198.51.100.30"), Port: 5353})
		packetConn.Close()
		var replyErr *socks5ReplyError
		if !errors.As(err, &replyErr) || replyErr.Reply != c.reply || socks5UdpRefusalHolds(err) != c.holds {
			t.Fatalf("reply %d: the write failed with %v, expected the reply, holding = %t", c.reply, err, c.holds)
		}
	}
}

// The association lives only as long as its control connection: when the
// proxy closes it, the owner is told first, then a read waiting on the relay
// fails, writes fail, and nothing more reaches the relay. A close by the owner
// tells the owner nothing.
func TestSocks5UdpAssociateEndsWithItsControlConnection(t *testing.T) {
	socks := newTestSocks5Server(t, testSocks5ServerSettings{})
	destination := newTestUdpDestination(t)
	failures := make(chan error, 4)
	onFailure := func(err error) {
		failures <- err
	}
	packetConn := newSocks5UdpPacketConn(t.Context(), testSocks5ProxySettings(socks, nil), defaultSocks5UdpAssociateSettings(), onFailure, nil)
	defer packetConn.Close()
	packetConn.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := packetConn.WriteTo([]byte("live"), destination.addr()); err != nil {
		t.Fatal(err)
	}
	association := testReceive(t, socks.associations, "the association")
	testReceive(t, association.datagrams, "the datagram at the relay")
	buffer := make([]byte, 64)
	if _, _, err := packetConn.ReadFrom(buffer); err != nil {
		t.Fatal(err)
	}

	readErrs := make(chan error, 1)
	go func() {
		_, _, err := packetConn.ReadFrom(buffer)
		readErrs <- err
	}()
	association.dropControl()
	if err := testReceive(t, readErrs, "the read's end"); err == nil {
		t.Fatal("a read went on past the association's end")
	}
	select {
	case failure := <-failures:
		if !errors.Is(failure, errSocks5UdpAssociationDropped) {
			t.Fatalf("the owner was told %v, expected the dropped association", failure)
		}
	default:
		t.Fatal("a read failed before the owner was told the association dropped")
	}
	if _, err := packetConn.WriteTo([]byte("after"), destination.addr()); err == nil {
		t.Fatal("a write went on past the association's end")
	}
	if datagrams := drainTestValues(association.datagrams); len(datagrams) != 0 {
		t.Fatalf("the relay got %d datagrams after the association ended", len(datagrams))
	}

	closedConn := newSocks5UdpPacketConn(t.Context(), testSocks5ProxySettings(socks, nil), defaultSocks5UdpAssociateSettings(), onFailure, nil)
	if _, err := closedConn.WriteTo([]byte("closed"), destination.addr()); err != nil {
		t.Fatal(err)
	}
	closedConn.Close()
	<-closedConn.runDone
	if failures := drainTestValues(failures); len(failures) != 0 {
		t.Fatalf("a close by the owner told the owner %v", failures)
	}
}

// Nothing reaches the proxy before the endpoint's first use, so an owner may
// open it under a lock, and an endpoint closed unused never reaches it at all.
func TestSocks5UdpAssociateSetsUpOnFirstUse(t *testing.T) {
	socks := newTestSocks5Server(t, testSocks5ServerSettings{})
	destination := newTestUdpDestination(t)
	unused := newSocks5UdpPacketConn(t.Context(), testSocks5ProxySettings(socks, nil), defaultSocks5UdpAssociateSettings(), nil, nil)
	unused.Close()
	if _, err := unused.WriteTo([]byte("closed"), destination.addr()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("a write after close failed with %v, expected the endpoint closed", err)
	}
	packetConn := newSocks5UdpPacketConn(t.Context(), testSocks5ProxySettings(socks, nil), defaultSocks5UdpAssociateSettings(), nil, nil)
	defer packetConn.Close()
	if count := socks.connections(); count != 0 {
		t.Fatalf("the proxy got %d connections before any use", count)
	}
	packetConn.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := packetConn.WriteTo([]byte("used"), destination.addr()); err != nil {
		t.Fatal(err)
	}
	if count := socks.connections(); count != 1 {
		t.Fatalf("the proxy got %d connections, expected the used endpoint's alone", count)
	}
}
