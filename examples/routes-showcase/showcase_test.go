package showcase_test

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	showcase "github.com/ericsonweah/rawgo/examples/routes-showcase"
)

func TestStandaloneMultiProtocolShowcaseEndToEnd(t *testing.T) {
	const token = "showcase-secret"
	svc := showcase.NewService(token)

	httpSrv := httptest.NewServer(svc.HTTP)
	defer httpSrv.Close()

	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("tcp listen: %v", err)
	}
	udpPC, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("udp listen: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = svc.ServeTCP(ctx, tcpLn) }()
	go func() { _ = svc.ServeUDP(ctx, udpPC) }()

	// 1. Native Go HTTP + stdlib ServeMux MountStrip
	respMux, err := http.Get(httpSrv.URL + "/legacy/ping")
	if err != nil {
		t.Fatalf("GET /legacy/ping: %v", err)
	}
	muxBody, _ := io.ReadAll(respMux.Body)
	_ = respMux.Body.Close()
	if respMux.StatusCode != http.StatusOK || string(muxBody) != "legacy-servemux-pong" {
		t.Fatalf("/legacy/ping -> %d %q", respMux.StatusCode, muxBody)
	}

	respNative, err := http.Get(httpSrv.URL + "/native/nodes/edge-07")
	if err != nil {
		t.Fatalf("GET /native/nodes/edge-07: %v", err)
	}
	nativeBody, _ := io.ReadAll(respNative.Body)
	_ = respNative.Body.Close()
	if !strings.Contains(string(nativeBody), `"nodeID":"edge-07"`) || respNative.Header.Get("X-Router") != "rawgo-routes" {
		t.Fatalf("native Go route unexpected: %s", nativeBody)
	}

	// 2. UDP stateless telemetry datagram -> updates cluster 1 metric via Dispatcher
	udpCli, err := net.Dial("udp", udpPC.LocalAddr().String())
	if err != nil {
		t.Fatalf("udp dial: %v", err)
	}
	defer udpCli.Close()
	_, _ = udpCli.Write([]byte("METRIC 1/cpu_pct 64.2"))
	_, _ = udpCli.Write([]byte("PING 7"))
	_ = udpCli.SetReadDeadline(time.Now().Add(2 * time.Second))
	var ubuf [32]byte
	un, err := udpCli.Read(ubuf[:])
	if err != nil || string(ubuf[:un]) != "PONG 7" {
		t.Fatalf("UDP PING = %q err=%v", ubuf[:un], err)
	}

	// 3. TCP line-framed control stream -> AUTH + update cluster 1 status to "draining" via Dispatcher
	tcpCli, err := net.DialTimeout("tcp", tcpLn.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("tcp dial: %v", err)
	}
	defer tcpCli.Close()
	tcpBR := bufio.NewReader(tcpCli)
	_, _ = fmt.Fprintf(tcpCli, "AUTH %s\n", token)
	line1, _ := tcpBR.ReadString('\n')
	if !strings.HasPrefix(line1, "OK") {
		t.Fatalf("TCP AUTH = %q", line1)
	}
	_, _ = tcpCli.Write([]byte("CLUSTER STATUS 1 draining\n"))
	line2, _ := tcpBR.ReadString('\n')
	if !strings.Contains(line2, "status=draining") {
		t.Fatalf("TCP CLUSTER STATUS = %q", line2)
	}

	// 4. Expressive HTTP APIResource Show verifies both TCP status update and UDP metric!
	reqShow, _ := http.NewRequest(http.MethodGet, httpSrv.URL+"/api/v1/clusters/1", nil)
	reqShow.Header.Set("Authorization", "Bearer "+token)
	respShow, err := http.DefaultClient.Do(reqShow)
	if err != nil {
		t.Fatalf("GET /api/v1/clusters/1: %v", err)
	}
	showBytes, _ := io.ReadAll(respShow.Body)
	_ = respShow.Body.Close()
	if respShow.StatusCode != http.StatusOK ||
		!strings.Contains(string(showBytes), `"status":"draining"`) ||
		!strings.Contains(string(showBytes), `"cpu_pct":"64.2"`) ||
		!strings.Contains(string(showBytes), `"/ws/clusters/1"`) {
		t.Fatalf("APIResource show body = %s", showBytes)
	}

	// 5. WebSocket HTTP upgrade + post-upgrade message dispatch via Dispatcher
	host := httpSrv.Listener.Addr().String()
	wsConn, err := dialWS(host, "/ws/clusters/1?token="+token)
	if err != nil {
		t.Fatalf("dialWS: %v", err)
	}
	defer wsConn.Close()
	if err := writeClientTextFrame(wsConn, `{"type":"cluster.inspect","id":"c-1"}`); err != nil {
		t.Fatalf("write ws frame: %v", err)
	}
	wsReply, err := readServerTextFrame(wsConn)
	if err != nil {
		t.Fatalf("read ws frame: %v", err)
	}
	var env map[string]any
	_ = json.Unmarshal(wsReply, &env)
	if !strings.Contains(string(wsReply), `"draining"`) {
		t.Fatalf("WS snapshot = %s", wsReply)
	}
}

func dialWS(host, path string) (net.Conn, error) {
	c, err := net.DialTimeout("tcp", host, 2*time.Second)
	if err != nil {
		return nil, err
	}
	var k [16]byte
	_, _ = rand.Read(k[:])
	secKey := base64.StdEncoding.EncodeToString(k[:])
	req := fmt.Sprintf(
		"GET %s HTTP/1.1\r\nHost: %s\r\nOrigin: http://%s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Protocol: rawgo.telemetry.v1\r\n\r\n",
		path, host, host, secKey,
	)
	if _, err := c.Write([]byte(req)); err != nil {
		_ = c.Close()
		return nil, err
	}
	resp, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: http.MethodGet})
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		_ = c.Close()
		return nil, fmt.Errorf("ws upgrade failed: status=%v err=%v", resp, err)
	}
	return c, nil
}

func writeClientTextFrame(w io.Writer, text string) error {
	b := []byte(text)
	mask := [4]byte{1, 2, 3, 4}
	hdr := []byte{0x81, 0x80 | byte(len(b)), mask[0], mask[1], mask[2], mask[3]}
	if len(b) > 125 {
		hdr = []byte{0x81, 0x80 | 126, byte(len(b) >> 8), byte(len(b)), mask[0], mask[1], mask[2], mask[3]}
	}
	masked := make([]byte, len(b))
	for i := range b {
		masked[i] = b[i] ^ mask[i&3]
	}
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	_, err := w.Write(masked)
	return err
}

func readServerTextFrame(r io.Reader) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := int(hdr[1] & 0x7F)
	if n == 126 {
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return nil, err
		}
		n = int(binary.BigEndian.Uint16(ext[:]))
	}
	out := make([]byte, n)
	_, err := io.ReadFull(r, out)
	return out, err
}
