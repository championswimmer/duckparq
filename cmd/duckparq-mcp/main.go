// Command duckparq-mcp is a stdio Model Context Protocol server that exposes a
// remote Duckparq instance (read-only) to MCP clients such as coding agents.
//
// Configuration:
//
//	DUCKPARQ_URL        base URL of the Duckparq instance (or --url)
//	DUCKPARQ_AGENT_KEY  agent key (dpqa_...) sent as a bearer token
//	--token-file PATH   read the agent key from a file instead of the environment
//
// The key is never accepted on the command line. Only stderr is used for logs;
// stdout carries the MCP protocol exclusively.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	dpmcp "github.com/championswimmer/duckparq/internal/mcp"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "dev"

const requestTimeout = 30 * time.Second

func main() {
	log.SetOutput(os.Stderr)
	log.SetFlags(0)
	log.SetPrefix("duckparq-mcp: ")
	if err := run(os.Args[1:], os.Getenv, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "duckparq-mcp:", err)
		os.Exit(1)
	}
}

type config struct {
	baseURL string
	token   string
}

// loadConfig resolves the URL and key; it fails fast with an actionable message.
func loadConfig(args []string, getenv func(string) string, stderr io.Writer) (config, bool, error) {
	fs := flag.NewFlagSet("duckparq-mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	urlFlag := fs.String("url", "", "Duckparq base URL (default $DUCKPARQ_URL)")
	tokenFile := fs.String("token-file", "", "file containing the agent key (default $DUCKPARQ_AGENT_KEY; never pass the key as an argument)")
	showVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		return config{}, false, err
	}
	if *showVersion {
		return config{}, true, nil
	}
	cfg := config{baseURL: strings.TrimSpace(*urlFlag)}
	if cfg.baseURL == "" {
		cfg.baseURL = strings.TrimSpace(getenv("DUCKPARQ_URL"))
	}
	if cfg.baseURL == "" {
		return cfg, false, errors.New("DUCKPARQ_URL is not set (or pass --url): set it to the base URL of your Duckparq instance, for example https://duckparq.example.com")
	}
	u, err := url.Parse(cfg.baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return cfg, false, fmt.Errorf("DUCKPARQ_URL %q is not a valid http(s) URL", cfg.baseURL)
	}
	if *tokenFile != "" {
		b, err := os.ReadFile(*tokenFile)
		if err != nil {
			return cfg, false, fmt.Errorf("cannot read --token-file: %w", err)
		}
		cfg.token = strings.TrimSpace(string(b))
	} else {
		cfg.token = strings.TrimSpace(getenv("DUCKPARQ_AGENT_KEY"))
	}
	if cfg.token == "" {
		return cfg, false, errors.New("DUCKPARQ_AGENT_KEY is not set (or pass --token-file): create a read-only agent key in the Duckparq UI and export it as DUCKPARQ_AGENT_KEY")
	}
	return cfg, false, nil
}

func run(args []string, getenv func(string) string, stderr io.Writer) error {
	cfg, showVersion, err := loadConfig(args, getenv, stderr)
	if err != nil {
		return err
	}
	if showVersion {
		fmt.Println("duckparq-mcp", version)
		return nil
	}
	backend := dpmcp.NewHTTPBackend(cfg.baseURL, cfg.token, &http.Client{Timeout: requestTimeout})
	server := dpmcp.NewServer(backend, dpmcp.Options{Version: version})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Printf("serving %s over stdio", cfg.baseURL)
	if err := server.Run(ctx, &sdk.StdioTransport{}); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}
