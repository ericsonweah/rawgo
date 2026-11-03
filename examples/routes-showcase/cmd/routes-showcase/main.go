package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	showcase "rawgo.local/examples/routes-showcase"
)

func main() {
	httpAddr := envOrDefault("RAWGO_HTTP_ADDR", "127.0.0.1:8091")
	tcpAddr := envOrDefault("RAWGO_TCP_ADDR", "127.0.0.1:8092")
	udpAddr := envOrDefault("RAWGO_UDP_ADDR", "127.0.0.1:8093")
	token := envOrDefault("RAWGO_ROUTES_TOKEN", "dev-routes-token")

	svc := showcase.NewService(token)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	tcpLn, err := net.Listen("tcp", tcpAddr)
	if err != nil {
		log.Fatalf("tcp listen %s: %v", tcpAddr, err)
	}
	udpPC, err := net.ListenPacket("udp", udpAddr)
	if err != nil {
		log.Fatalf("udp listen %s: %v", udpAddr, err)
	}

	httpSrv := &http.Server{
		Addr:              httpAddr,
		Handler:           svc.HTTP,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() { _ = svc.TCP.Serve(ctx, tcpLn) }()
	go func() { _ = svc.UDP.ServePacketConn(ctx, udpPC) }()
	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http listen %s: %v", httpAddr, err)
		}
	}()

	fmt.Printf("rawgo-routes standalone showcase running:\n")
	fmt.Printf("  HTTP + WS : http://%s\n", httpAddr)
	fmt.Printf("  TCP       : %s\n", tcpLn.Addr().String())
	fmt.Printf("  UDP       : %s\n", udpPC.LocalAddr().String())

	<-ctx.Done()

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutCtx)
	_ = svc.Shutdown(shutCtx)
}

func envOrDefault(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
