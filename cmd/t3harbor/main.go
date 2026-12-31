// Command t3harbor runs the T3 Harbor hub: TLS termination, host-based
// routing, console UI and the tunnel endpoint for host agents.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/myflv/t3-harbor/internal/hub"
	"github.com/myflv/t3-harbor/internal/web"
)

func main() {
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("t3harbor", hub.Version)
		return
	}

	logger := log.New(os.Stderr, "t3harbor: ", log.LstdFlags|log.Lmsgprefix)
	cfg, err := hub.ConfigFromEnv(os.Getenv)
	if err != nil {
		logger.Fatalf("config: %v", err)
	}
	cfg.Log = logger

	server, err := hub.NewServer(cfg, web.Assets())
	if err != nil {
		logger.Fatalf("start: %v", err)
	}
	defer func() { _ = server.Close() }()

	if server.SetupRequired() {
		fmt.Fprintf(os.Stderr, "\n  T3 Harbor 尚未初始化：请打开控制台完成初始化向导，创建管理员账号。\n\n")
	}

	// Request the HTTPS certificate before serving when a domain and DNS
	// credentials are configured. On failure the self-signed fallback stays
	// active and the server still starts.
	certCtx, cancelCert := context.WithTimeout(context.Background(), 3*time.Minute)
	if err := server.EnsureCertificate(certCtx); err != nil {
		logger.Printf("certificate: %v (continuing with self-signed certificate)", err)
	}
	cancelCert()

	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		logger.Fatalf("listen %s: %v", cfg.Addr, err)
	}
	// Serve HTTPS and plain HTTP on the same port (chosen per connection).
	serveLn := server.WrapListener(ln)
	httpSrv := &http.Server{
		Handler:           server.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          logger,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		logger.Printf("%s listening on %s (data: %s)", hub.Version, cfg.Addr, cfg.DataDir)
		logConsoleURL(logger, cfg.Scheme, cfg.Domain, cfg.PublicPort)
		if err := httpSrv.Serve(serveLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Printf("serve: %v", err)
			stop()
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		logger.Printf("shutdown: %v", err)
	}
}

func logConsoleURL(logger *log.Logger, scheme, domain string, port int) {
	if scheme == "" {
		scheme = "https"
	}
	host := "localhost"
	if domain != "" {
		host = "connect." + domain
	}
	addr := host
	if port > 0 && port != 443 {
		addr = fmt.Sprintf("%s:%d", host, port)
	}
	if domain == "" {
		logger.Printf("console: %s://%s (set T3HARBOR_DOMAIN to expose environments)", scheme, addr)
		return
	}
	logger.Printf("console: %s://%s", scheme, addr)
}
