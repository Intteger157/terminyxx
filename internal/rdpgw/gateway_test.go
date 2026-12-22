package rdpgw

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// Vectors from IronRDP's crates/ironrdp-testsuite-core/tests/rdcleanpath.rs.
var (
	requestDER = []byte{
		0x30, 0x32, 0xA0, 0x4, 0x2, 0x2, 0xD, 0x3E, 0xA2, 0xD, 0xC, 0xB, 0x64, 0x65, 0x73, 0x74, 0x69, 0x6E, 0x61, 0x74,
		0x69, 0x6F, 0x6E, 0xA3, 0xC, 0xC, 0xA, 0x70, 0x72, 0x6F, 0x78, 0x79, 0x20, 0x61, 0x75, 0x74, 0x68, 0xA5, 0x5, 0xC,
		0x3, 0x50, 0x43, 0x42, 0xA6, 0x6, 0x4, 0x4, 0xDE, 0xAD, 0xBE, 0xFF,
	}
	responseDER = []byte{
		0x30, 0x34, 0xA0, 0x4, 0x2, 0x2, 0xD, 0x3E, 0xA6, 0x6, 0x4, 0x4, 0xDE, 0xAD, 0xBE, 0xFF, 0xA7, 0x14, 0x30, 0x12,
		0x4, 0x4, 0xDE, 0xAD, 0xBE, 0xFF, 0x4, 0x4, 0xDE, 0xAD, 0xBE, 0xFF, 0x4, 0x4, 0xDE, 0xAD, 0xBE, 0xFF, 0xA9, 0xE,
		0xC, 0xC, 0x31, 0x39, 0x32, 0x2E, 0x31, 0x36, 0x38, 0x2E, 0x37, 0x2E, 0x39, 0x35,
	}
	httpErrorDER = []byte{
		0x30, 0x15, 0xA0, 0x4, 0x2, 0x2, 0xD, 0x3E, 0xA1, 0xD, 0x30, 0xB, 0xA0, 0x3, 0x2, 0x1, 0x1, 0xA1, 0x4, 0x2, 0x2,
		0x1, 0xF4,
	}
)

func TestPDUVectors(t *testing.T) {
	p, err := decodePDU(requestDER)
	if err != nil {
		t.Fatal(err)
	}
	if p.Destination != "destination" || p.ProxyAuth != "proxy auth" || p.PreconnectionBlob != "PCB" ||
		!bytes.Equal(p.X224, []byte{0xDE, 0xAD, 0xBE, 0xFF}) {
		t.Fatalf("decoded request: %+v", p)
	}
	if n, _ := derLength(requestDER); n != len(requestDER) {
		t.Fatalf("derLength = %d, want %d", n, len(requestDER))
	}
	x := []byte{0xDE, 0xAD, 0xBE, 0xFF}
	got, err := encodeResponse("192.168.7.95", x, [][]byte{x, x, x})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, responseDER) {
		t.Fatalf("response:\n got %x\nwant %x", got, responseDER)
	}
	if got := encodeError(pduError{Code: errGeneral, HTTPStatus: 500}); !bytes.Equal(got, httpErrorDER) {
		t.Fatalf("error:\n got %x\nwant %x", got, httpErrorDER)
	}
}

func TestConnectionConfirm(t *testing.T) {
	ok := []byte{0x03, 0, 0, 19, 14, 0xD0, 0, 0, 0x12, 0x34, 0, 0x02, 0x1F, 0x08, 0, 0x02, 0, 0, 0}
	n, err := parseConnectionConfirm(ok)
	if err != nil || n.failed || n.selected != protocolHybrid {
		t.Fatalf("got %+v, %v", n, err)
	}
	fail := []byte{0x03, 0, 0, 19, 14, 0xD0, 0, 0, 0x12, 0x34, 0, 0x03, 0, 0x08, 0, 0x05, 0, 0, 0}
	n, err = parseConnectionConfirm(fail)
	if err != nil || !n.failed || n.code != 5 {
		t.Fatalf("got %+v, %v", n, err)
	}
	if !validConnectionRequest(probeConnectionRequest()) {
		t.Fatal("probe request should be a valid connection request")
	}
}

// fakeServer answers the X.224 request selecting CredSSP, upgrades to TLS
// with a self-signed certificate and echoes everything after that.
func fakeServer(t *testing.T) (host string, port int) {
	t.Helper()
	return serveCertificates(t, nil, testCertificate(t, time.Now().Add(time.Hour)))
}

func testCertificate(t *testing.T, expires time.Time) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "rdp-test"},
		NotBefore:    expires.Add(-2 * time.Hour),
		NotAfter:     expires,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// Serve successive certificates at one endpoint. Report application bytes
// received inside TLS on each connection, excluding the X.224 handshake.
func serveCertificates(t *testing.T, counts chan<- int64, certs ...tls.Certificate) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			cfg := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: certs[:1]}
			if len(certs) > 1 {
				certs = certs[1:]
			}
			go func(c net.Conn) {
				defer c.Close()
				if _, err := readTPKT(c); err != nil {
					return
				}
				cc := []byte{0x03, 0, 0, 19, 14, 0xD0, 0, 0, 0x12, 0x34, 0, 0x02, 0, 0x08, 0, 0x02, 0, 0, 0}
				if _, err := c.Write(cc); err != nil {
					return
				}
				tc := tls.Server(c, cfg)
				n, _ := io.Copy(tc, tc)
				if counts != nil {
					counts <- n
				}
			}(c)
		}
	}()
	a := ln.Addr().(*net.TCPAddr)
	return "127.0.0.1", a.Port
}

func TestGatewaySession(t *testing.T) {
	host, port := fakeServer(t)
	dest := net.JoinHostPort(host, strconv.Itoa(port))
	trust := NewTrustStore(filepath.Join(t.TempDir(), "rdp_known_certs"))

	chain, err := Probe(context.Background(), host, port)
	if err != nil {
		t.Fatal(err)
	}
	var ue *UntrustedError
	if err := trust.Check(dest, host, chain); !errors.As(err, &ue) || ue.Changed {
		t.Fatalf("expected an unknown-certificate error, got %v", err)
	}

	g := New(trust)
	defer g.Shutdown()

	// Untrusted: the gateway refuses after the TLS handshake.
	url, token, err := g.Begin(context.Background(), "tab1").Issue(host, port)
	if err != nil {
		t.Fatal(err)
	}
	if resp := roundTrip(t, url, token); resp.Error.Code != errUntrusted {
		t.Fatalf("expected errUntrusted, got %+v", resp.Error)
	}
	if g.LastError("tab1") == "" {
		t.Fatal("LastError should explain the failure")
	}

	if err := trust.Trust(dest, ue.Fingerprint, ue.Cert); err != nil {
		t.Fatal(err)
	}
	url, token, err = g.Begin(context.Background(), "tab1").Issue(host, port)
	if err != nil {
		t.Fatal(err)
	}
	ws := dialWS(t, url)
	defer ws.Close()
	sendRequest(t, ws, token)
	resp := readPDU(t, ws)
	if resp.Error.Code != 0 || len(resp.ServerCertChain) != 1 || len(resp.X224) != 19 {
		t.Fatalf("unexpected response %+v", resp)
	}
	// After the handshake the socket relays the stream (the fake echoes).
	if err := ws.WriteMessage(websocket.BinaryMessage, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	_, data, err := ws.ReadMessage()
	if err != nil || string(data) != "hello" {
		t.Fatalf("echo: %q, %v", data, err)
	}

	// A ticket is single-use.
	if conn, resp, err := websocket.DefaultDialer.Dial(url, nil); err == nil || resp == nil || resp.StatusCode != 401 {
		if conn != nil {
			conn.Close()
		}
		t.Fatalf("accepted reused ticket: %v, %v", resp, err)
	}

	g.Close("tab1")
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, err := ws.ReadMessage(); err == nil {
		t.Fatal("Close should end the session")
	}
}

func dialWS(t *testing.T, url string) *websocket.Conn {
	t.Helper()
	ws, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

func TestRDPUpgradeRequiresOriginAndTicket(t *testing.T) {
	const origin = "http://wails.localhost"
	g := New(nil, origin)
	defer g.Shutdown()
	wsURL, proxyAuth, err := g.Begin(context.Background(), "tab").Issue("localhost", 3389)
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := url.Parse(wsURL)
	if err != nil {
		t.Fatal(err)
	}
	if endpoint.Query().Get("t") == proxyAuth {
		t.Fatal("the protocol token must not appear in the URL")
	}
	for _, tc := range []struct {
		url    string
		origin string
		status int
	}{
		{wsURL, "https://example.org", http.StatusForbidden},
		{strings.SplitN(wsURL, "?", 2)[0], origin, http.StatusUnauthorized},
	} {
		conn, resp, err := websocket.DefaultDialer.Dial(tc.url, http.Header{"Origin": {tc.origin}})
		if conn != nil {
			_ = conn.Close()
		}
		if err == nil || resp == nil || resp.StatusCode != tc.status {
			t.Fatalf("origin %q: got %v, %v, want HTTP %d", tc.origin, resp, err, tc.status)
		}
	}
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Origin": {origin}})
	if err != nil {
		t.Fatalf("valid origin and unused ticket were rejected: %v", err)
	}
	_ = conn.Close()
}

func sendRequest(t *testing.T, ws *websocket.Conn, token string) {
	t.Helper()
	req, err := asn1.Marshal(pdu{Version: rdcleanpathVersion, Destination: "x", ProxyAuth: token, X224: probeConnectionRequest()})
	if err != nil {
		t.Fatal(err)
	}
	// Split across two messages: the gateway must reassemble.
	if err := ws.WriteMessage(websocket.BinaryMessage, req[:3]); err != nil {
		t.Fatal(err)
	}
	if err := ws.WriteMessage(websocket.BinaryMessage, req[3:]); err != nil {
		t.Fatal(err)
	}
}

func readPDU(t *testing.T, ws *websocket.Conn) *pdu {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, data, err := ws.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	p, err := decodePDU(data)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func roundTrip(t *testing.T, url, token string) *pdu {
	t.Helper()
	ws := dialWS(t, url)
	defer ws.Close()
	sendRequest(t, ws, token)
	return readPDU(t, ws)
}

func TestChannelTicketsAreSingleUse(t *testing.T) {
	g := New(nil)
	defer g.Shutdown()
	got := make(chan context.Context, 1)
	attempt := g.Begin(context.Background(), "tab1")
	url, err := attempt.IssueChannel(func(ctx context.Context, _ *websocket.Conn) { got <- ctx }, nil)
	if err != nil {
		t.Fatal(err)
	}
	ws, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.Close()
	if ctx := <-got; ctx != attempt.Context() {
		t.Fatal("side channel attached to the wrong attempt")
	}
	if _, resp, err := websocket.DefaultDialer.Dial(url, nil); err == nil || resp == nil || resp.StatusCode != 401 {
		t.Fatalf("second use: %v %v", err, resp)
	}
	bad := url[:strings.LastIndex(url, "=")+1] + "00"
	if _, _, err := websocket.DefaultDialer.Dial(bad, nil); err == nil {
		t.Fatal("unknown ticket accepted")
	}
}

func TestCloseCancelsPendingRDPConnection(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	address := ln.Addr().(*net.TCPAddr)
	g := New(nil)
	defer g.Shutdown()

	probe := g.Begin(context.Background(), "probe")
	g.Close("probe")
	if _, _, err := probe.Issue("localhost", 3389); !errors.Is(err, context.Canceled) {
		t.Fatalf("closed probe was able to issue a ticket: %v", err)
	}

	url, token, err := g.Begin(context.Background(), "relay").Issue(address.IP.String(), address.Port)
	if err != nil {
		t.Fatal(err)
	}
	ws := dialWS(t, url)
	defer ws.Close()
	sendRequest(t, ws, token)
	_ = ln.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
	peer, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	_ = peer.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := readTPKT(peer); err != nil {
		t.Fatal(err)
	}
	// The ordinary X.224 handshake is still waiting for our test server.
	g.Close("relay")
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, err := ws.ReadMessage(); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected the WebSocket to close promptly: %v", err)
	}
	if _, err := peer.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected the upstream connection to close promptly: %v", err)
	}
}

func TestReplacementKeepsItsOwnSideChannel(t *testing.T) {
	g := New(nil)
	defer g.Shutdown()
	earlier := g.Begin(context.Background(), "tab")
	handler := func(context.Context, *websocket.Conn) {}
	oldURL, err := earlier.IssueChannel(handler, nil)
	if err != nil {
		t.Fatal(err)
	}
	current := g.Begin(context.Background(), "tab")
	currentURL, err := current.IssueChannel(handler, nil)
	if err != nil {
		t.Fatal(err)
	}
	earlier.Close()
	if _, resp, err := websocket.DefaultDialer.Dial(oldURL, nil); err == nil || resp == nil || resp.StatusCode != 401 {
		t.Fatalf("old ticket remained usable: %v", err)
	}
	dialWS(t, currentURL).Close()
}

func TestTrustStoreListRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rdp_known_certs")
	// A file written by an older version has only "dest fp".
	if err := os.WriteFile(path, []byte("old.lan:3389 AA:BB\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewTrustStore(path)
	cert := &x509.Certificate{Subject: pkix.Name{CommonName: "srv one"}, NotAfter: time.Unix(2000000000, 0)}
	if err := s.Trust("New.LAN:3389", "CC:DD", cert); err != nil {
		t.Fatal(err)
	}
	list, err := s.List()
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if list[0].Dest != "new.lan:3389" || list[0].Subject != "CN=srv one" || list[0].NotAfter != 2000000000 || list[0].Added == 0 {
		t.Fatalf("new entry = %+v", list[0])
	}
	if list[1].Dest != "old.lan:3389" || list[1].Fingerprint != "AA:BB" || list[1].Subject != "" {
		t.Fatalf("old entry = %+v", list[1])
	}
	if fp, ok := s.Lookup("new.lan:3389"); !ok || fp != "CC:DD" {
		t.Fatalf("lookup = %q %v", fp, ok)
	}
	if err := s.Remove("OLD.lan:3389"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Lookup("old.lan:3389"); ok {
		t.Fatal("removed entry still trusted")
	}
	if err := s.Remove("old.lan:3389"); err == nil {
		t.Fatal("removing a missing entry succeeded")
	}
}

func TestCertificateChangedAfterProbeStopsRelay(t *testing.T) {
	counts := make(chan int64, 2)
	cert := func() tls.Certificate { return testCertificate(t, time.Now().Add(time.Hour)) }
	host, port := serveCertificates(t, counts, cert(), cert())
	dest := net.JoinHostPort(host, strconv.Itoa(port))
	trust := NewTrustStore(filepath.Join(t.TempDir(), "certs"))
	g := New(trust)
	defer g.Shutdown()
	chain, err := Probe(t.Context(), host, port)
	if err != nil {
		t.Fatal(err)
	}
	fp := Fingerprint(chain[0])
	if err := trust.Trust(dest, fp, chain[0]); err != nil {
		t.Fatal(err)
	}
	if err := trust.Check(dest, host, chain); err != nil {
		t.Fatal(err)
	}
	endpoint, token, err := g.Begin(t.Context(), "tab").Issue(host, port)
	if err != nil {
		t.Fatal(err)
	}
	ws := dialWS(t, endpoint)
	defer ws.Close()
	sendRequest(t, ws, token)
	// Queue a synthetic record before the server replies. Even queued bytes
	// must stay local when the working TLS certificate changed.
	if err := ws.WriteMessage(websocket.BinaryMessage, []byte("synthetic record")); err != nil {
		t.Fatal(err)
	}
	response := readPDU(t, ws)
	if response.Error.Code != errUntrusted || len(response.ServerCertChain) != 0 ||
		!strings.HasPrefix(g.LastError("tab"), "RDPCERT_CHANGED|") {
		t.Fatal("expected changed certificate refusal")
	}
	for range 2 {
		select {
		case n := <-counts:
			if n != 0 {
				t.Fatal("application data reached untrusted server")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("TLS connection not closed")
		}
	}
	if saved, ok := trust.Lookup(dest); !ok || saved != fp {
		t.Fatal("stored fingerprint changed")
	}
}

func TestExplicitTrustOfExpiredCertificate(t *testing.T) {
	host, port := serveCertificates(t, nil, testCertificate(t, time.Now().Add(-time.Hour)))
	dest := net.JoinHostPort(host, strconv.Itoa(port))
	trust := NewTrustStore(filepath.Join(t.TempDir(), "certs"))
	chain, err := Probe(t.Context(), host, port)
	if err != nil {
		t.Fatal(err)
	}
	var ue *UntrustedError
	if !errors.As(trust.Check(dest, host, chain), &ue) || !ue.NotAfter.Before(time.Now()) {
		t.Fatal("unknown expired certificate must require approval")
	}
	if err := trust.Trust(dest, ue.Fingerprint, ue.Cert); err != nil {
		t.Fatal(err)
	}
	if err := trust.Check(dest, host, chain); err != nil {
		t.Fatal(err)
	}
	if trust.Check("other:3389", host, chain) == nil {
		t.Fatal("trust crossed destinations")
	}
	g := New(trust)
	defer g.Shutdown()
	endpoint, token, err := g.Begin(t.Context(), "tab").Issue(host, port)
	if err != nil {
		t.Fatal(err)
	}
	if resp := roundTrip(t, endpoint, token); resp.Error.Code != 0 || len(resp.ServerCertChain) != 1 {
		t.Fatal("explicitly trusted expired certificate rejected")
	}
}

func TestGatewayTicketBoundaries(t *testing.T) {
	const origin = "http://wails.localhost"
	g := New(nil, origin)
	defer g.Shutdown()
	a := g.Begin(t.Context(), "tab")
	main, _, err := a.Issue("127.0.0.1", 3389)
	if err != nil {
		t.Fatal(err)
	}
	side, err := a.IssueChannel(func(context.Context, *websocket.Conn) { t.Error("unauthorized handler") }, nil)
	if err != nil {
		t.Fatal(err)
	}
	deny := func(endpoint string, h http.Header, status int) {
		t.Helper()
		ws, r, err := websocket.DefaultDialer.Dial(endpoint, h)
		if ws != nil {
			ws.Close()
		}
		if err == nil || r == nil || r.StatusCode != status {
			t.Fatalf("expected HTTP %d", status)
		}
	}
	for _, endpoint := range []string{main, side} {
		deny(strings.Split(endpoint, "?")[0], nil, 401)
		deny(endpoint, http.Header{"Origin": {"https://example.invalid"}}, 403)
		deny(endpoint, http.Header{"Origin": {origin, origin}}, 403)
	}
	deny(strings.Replace(main, "/rdp?", "/channel?", 1), nil, 401)
	deny(strings.Replace(side, "/channel?", "/rdp?", 1), nil, 401)
	g.mu.Lock()
	if len(g.tickets) != 1 || len(g.chTickets) != 1 {
		t.Error("invalid origin or wrong channel consumed a ticket")
	}
	for _, v := range g.tickets {
		v.expires = time.Now().Add(-time.Second)
	}
	for _, v := range g.chTickets {
		v.expires = time.Now().Add(-time.Second)
	}
	g.mu.Unlock()
	deny(main, nil, 401)
	deny(side, nil, 401)
	b := g.Begin(t.Context(), "other")
	main, _, err = b.Issue("127.0.0.1", 3389)
	if err != nil {
		t.Fatal(err)
	}
	ws := dialWS(t, main)
	defer ws.Close()
	sendRequest(t, ws, "incorrect")
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, err := ws.ReadMessage(); err == nil || g.LastError("other") != "invalid RDP connection ticket" {
		t.Fatal("bad proxy auth was not rejected")
	}
	deny(main, nil, 401)
	b.Close()
	if g.LastError("other") != "" {
		t.Fatal("error retained after close")
	}
}

func TestSignInTraceMetadataOnly(t *testing.T) {
	var out bytes.Buffer
	tr := signInTracer{logger: log.New(&out, "", 0), dir: "test", id: 37}
	token := func(kind byte, offsets ...int) []byte {
		b := make([]byte, 88)
		copy(b, "NTLMSSP\x00")
		b[8] = kind
		for _, off := range offsets {
			value := "private-marker"
			binary.LittleEndian.PutUint16(b[off:], uint16(len(value)))
			binary.LittleEndian.PutUint32(b[off+4:], uint32(len(b)))
			b = append(b, value...)
		}
		return b
	}
	b, err := asn1.Marshal(tsRequest{Version: 6, NegoTokens: []negoData{{token(2, 12)}, {token(3, 28, 36, 44)}}, AuthInfo: []byte("private-marker"), ErrorCode: 0xC000006D})
	if err != nil {
		t.Fatal(err)
	}
	tr.feed(b[:12])
	tr.feed(b[12:])
	tr.feed([]byte("private-marker"))
	if !tr.done || tr.buf != nil {
		t.Fatal("trace buffer retained")
	}
	for _, bad := range []string{"private-marker", fmt.Sprintf("% x", b[:12]), "user=", "domain=", "workstation=", "target="} {
		if strings.Contains(out.String(), bad) {
			t.Fatal("private protocol field in trace")
		}
	}
	for _, want := range []string{"session=37", "NTLM CHALLENGE", "NTLM AUTHENTICATE", "authInfo=14B", "0xC000006D", "unparsable"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %s", want)
		}
	}
}
