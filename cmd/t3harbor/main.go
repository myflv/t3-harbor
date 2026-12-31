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
	"strings"
	"syscall"
	"time"

	"github.com/myflv/t3-harbor/internal/hub"
	"github.com/myflv/t3-harbor/internal/web"
)

func main() {
	var (
		addr          = flag.String("addr", ":18443", "TLS listen address")
		dataDir       = flag.String("data-dir", "./data", "directory for the database and TLS state")
		domain        = flag.String("domain", "", "public base domain, e.g. t3.example.com (can also be set in the console)")
		publicPort    = flag.Int("public-port", 0, "public port used in generated URLs (defaults to the listen port)")
		adminUser     = flag.String("admin-user", "admin", "bootstrap admin login name (first start only)")
		adminPassword = flag.String("admin-password", os.Getenv("T3HARBOR_ADMIN_PASSWORD"), "bootstrap admin password (first start only; random if empty)")
		adminName     = flag.String("admin-name", "管理员", "bootstrap admin display name (first start only)")
		showVersion   = flag.Bool("version", false, "print version and exit")
	)
	flag.Parse()

	if *showVersion {
		fmt.Println("t3harbor", hub.Version)
		return
	}

	logger := log.New(os.Stderr, "t3harbor: ", log.LstdFlags|log.Lmsgprefix)
	server, err := hub.NewServer(hub.Config{
		Addr:          *addr,
		DataDir:       *dataDir,
		Domain:        *domain,
		PublicPort:    *publicPort,
		AdminUsername: *adminUser,
		AdminPassword: *adminPassword,
		AdminName:     *adminName,
		Log:           logger,
	}, web.Assets())
	if err != nil {
		logger.Fatalf("start: %v", err)
	}
	defer func() { _ = server.Close() }()

	if server.SetupRequired() {
		fmt.Fprintf(os.Stderr, "\n  T3 Harbor 尚未初始化：请打开控制台完成初始化向导，创建管理员账号。\n  （也可以在下次启动时传入 --admin-password 直接初始化。）\n\n")
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		logger.Fatalf("listen %s: %v", *addr, err)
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
		port := *addr
		if _, p, err := net.SplitHostPort(*addr); err == nil {
			port = p
		} else if strings.HasPrefix(port, ":") {
			port = port[1:]
		}
		logger.Printf("%s listening on %s (HTTPS/HTTP, data: %s)", hub.Version, *addr, *dataDir)
		if *domain != "" {
			logger.Printf("console: https://connect.%s:%s", *domain, port)
		} else {
			logger.Printf("console: https://localhost:%s (configure a domain in the console to expose environments)", port)
		}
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
