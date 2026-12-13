// Command aisathome-gateway runs an AIs@home project gateway. "aisathome-gateway keys"
// manages per-user API keys in the keys file; "aisathome-gateway project-key" makes a key for
// a science project. "aisathome-gateway -config gateway.json -check" reads the config file, names the
// keys the gateway does not know, and exits.
//
// SPDX-License-Identifier: Apache-2.0
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/aisathome/aisathome/gateway"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "accounts" { // operator tool, not the server
		if err := runAccounts(os.Args[2:], os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "keys" { // operator tool, not the server
		if err := runKeys(os.Args[2:], os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "project-key" { // operator tool, not the server
		if err := runProjectKey(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return
	}
	addr := flag.String("addr", ":8080", "listen address")
	cfgPath := flag.String("config", "gateway.json", "config file (JSON)")
	check := flag.Bool("check", false, "read the config file, name the keys the gateway does not know, then exit")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	cfg, err := loadConfig(*cfgPath)
	if *check { // the file's JSON and keys only: nothing is opened or started
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("config ok")
		return
	}
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}
	g, err := gateway.New(cfg, log)
	if err != nil {
		log.Error("starting gateway", "err", err)
		os.Exit(1)
	}

	// SIGHUP reloads API keys and node tokens without dropping node connections
	// (systemctl reload). Revoked node tokens disconnect their nodes.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		for range hup {
			c, err := loadConfig(*cfgPath)
			if err != nil {
				log.Error("reload failed, keeping the old config", "err", err)
				continue
			}
			if err := g.Reload(c); err != nil {
				log.Error("reload failed, keeping the old config", "err", err)
				continue
			}
			log.Info("config reloaded", "api_keys", len(c.APIKeys)+len(c.Keys), "node_tokens", len(c.NodeTokens))
			if keys := gateway.RestartNeeded(cfg, c); len(keys) > 0 {
				log.Warn("config changes that a reload does not apply: they take effect at the next restart", "keys", keys)
			}
		}
	}()
	srv := &http.Server{Addr: *addr, Handler: g.Handler(), ReadHeaderTimeout: 10 * time.Second}
	var front *http.Server // the private listener for Open WebUI (forward_users keys)
	if cfg.FrontendAddr != "" {
		front = &http.Server{Addr: cfg.FrontendAddr, Handler: g.FrontendHandler(), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			log.Info("front-end listener", "addr", cfg.FrontendAddr)
			if err := front.ListenAndServe(); err != http.ErrServerClosed {
				log.Error("front-end listener stopped", "err", err)
				os.Exit(1)
			}
		}()
	}

	// SIGTERM (systemctl stop, podman stop) and Ctrl-C: stop taking requests, give running
	// ones a moment, then save state (daily budgets) before exiting.
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM, os.Interrupt)
	done := make(chan struct{})
	go func() {
		<-term
		log.Info("shutting down")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if front != nil {
			front.Shutdown(ctx)
		}
		srv.Shutdown(ctx)
		if err := g.Close(); err != nil {
			log.Error("saving state", "err", err)
		}
		close(done)
	}()

	log.Info("gateway listening", "addr", *addr, "id", cfg.GatewayID)
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		log.Error("server stopped", "err", err)
		g.Close()
		os.Exit(1)
	}
	<-done
}

func loadConfig(path string) (gateway.Config, error) {
	var cfg gateway.Config
	b, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("reading %s: %w", path, err)
	}
	if cfg, err = gateway.ParseConfig(b); err != nil {
		return cfg, fmt.Errorf("parsing %s: %w", path, err)
	}
	return cfg, nil
}
