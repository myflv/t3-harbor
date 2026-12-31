// Command t3harbor-agent runs the T3 Harbor host agent: it dials out to the
// hub, supervises local t3code processes and bridges environment traffic.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/myflv/t3-harbor/internal/agent"
)

func main() {
	var (
		hubURL   = flag.String("hub", os.Getenv("T3HARBOR_HUB"), "hub URL, e.g. https://connect.example.com:18443")
		token    = flag.String("token", os.Getenv("T3HARBOR_TOKEN"), "host access token (t3h_...)")
		dataDir  = flag.String("data-dir", "", "agent state directory (default ~/.t3harbor)")
		t3Path   = flag.String("t3", "t3", "path to the t3 CLI executable")
		insecure = flag.Bool("insecure", false, "skip TLS verification of the hub (self-signed certificates)")
		caPath   = flag.String("ca", "", "PEM CA bundle to trust for the hub certificate")
		showVer  = flag.Bool("version", false, "print version and exit")
	)
	flag.Parse()

	if *showVer {
		fmt.Println("t3harbor-agent", agent.Version)
		return
	}
	if *hubURL == "" || *token == "" {
		fmt.Fprintln(os.Stderr, "usage: t3harbor-agent --hub https://connect.example.com:18443 --token t3h_...")
		flag.PrintDefaults()
		os.Exit(2)
	}

	logger := log.New(os.Stderr, "t3harbor-agent: ", log.LstdFlags|log.Lmsgprefix)
	a, err := agent.New(agent.Config{
		HubURL:   *hubURL,
		Token:    *token,
		DataDir:  *dataDir,
		T3Path:   *t3Path,
		Insecure: *insecure,
		CAPath:   *caPath,
		Logf:     logger.Printf,
	})
	if err != nil {
		logger.Fatalf("init: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		a.Stop()
	}()
	logger.Printf("%s starting (hub %s, t3 %s)", agent.Version, *hubURL, *t3Path)
	if err := a.Run(ctx); err != nil {
		logger.Fatalf("run: %v", err)
	}
	logger.Printf("stopped; t3code processes are left running")
}
