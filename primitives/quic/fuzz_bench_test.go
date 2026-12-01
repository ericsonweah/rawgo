package quic

import (
	"bytes"
	"net"
	"testing"
)

func FuzzPeekWireHeaderAndQPACK(f *testing.F) {
	f.Add([]byte{0xc0, 0x00, 0x00, 0x00, 0x01, 0x08, 1, 2, 3, 4, 5, 6, 7, 8, 0x08, 8, 7, 6, 5, 4, 3, 2, 1, 0x00, 0x10})
	f.Add(EncodeQPACKFieldSection([]HeaderField{
		{Name: ":method", Value: "GET"},
		{Name: ":path", Value: "/healthz"},
		{Name: "x-custom", Value: "rawgo"},
	}))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _, _, _, _ = PeekWireHeader(data, defaultConnIDLen)
		_, _, _ = DecodeVarInt(data)
		_, _ = ParseTransportParameters(data)
		if fields, err := DecodeQPACKFieldSection(data); err == nil && len(fields) <= 64 {
			encoded := EncodeQPACKFieldSection(fields)
			decoded, err2 := DecodeQPACKFieldSection(encoded)
			if err2 != nil {
				t.Fatalf("roundtrip QPACK decode failed: %v", err2)
			}
			if len(decoded) != len(fields) {
				t.Fatalf("roundtrip QPACK length mismatch: got %d want %d", len(decoded), len(fields))
			}
		}
		_, _, _ = readH3Frame(bytes.NewReader(data))
	})
}

func BenchmarkListenerHandleDatagramLookup(b *testing.B) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer pc.Close()
	srvTLS, _ := generateTestTLSCert(b)
	ln := &Listener{
		pc:       pc,
		ownsPC:   false,
		tlsCfg:   srvTLS,
		conns:    make(map[string]*Conn),
		origMap:  make(map[string]*Conn),
		acceptCh: make(chan *Conn, 8),
		closedCh: make(chan struct{}),
	}
	// Short-header packet with unknown 8-byte DCID hits both PeekWireHeader and Listener.conns[string(dcid)] lookup.
	pkt := []byte{0x40, 1, 2, 3, 4, 5, 6, 7, 8, 0xaa, 0xbb, 0xcc, 0xdd}
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 4433}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ln.HandleDatagram(pkt, addr)
	}
}
