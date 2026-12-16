package main

import (
	"log"
	"net/http"
	"os"

	"kgpanel/panel/internal/api"
	"kgpanel/panel/internal/bootstrap"
	"kgpanel/panel/internal/config"
	"kgpanel/panel/internal/store"
	"kgpanel/panel/internal/version"
	"kgpanel/panel/internal/web"
)

func main() {
	cfg := config.Load()
	if cfg.Secret == "" {
		log.Fatal("KGPANEL_SECRET / -secret is required (generate: openssl rand -hex 32)")
	}
	st, err := store.New(cfg.Data)
	if err != nil {
		log.Fatalf("store: %v", err)
	}
	// First-run setup from the environment, so a scripted install comes up with
	// its admin and local node already in place. A no-op once users exist, and a
	// no-op entirely if the env is unset (the web wizard then handles setup).
	if err := bootstrap.Run(st, bootstrap.Config{
		Username:  cfg.BootstrapUser,
		Password:  cfg.BootstrapPassword,
		NodeName:  cfg.BootstrapNodeName,
		NodeURL:   cfg.BootstrapNodeURL,
		NodeToken: cfg.BootstrapNodeToken,
	}); err != nil {
		log.Fatalf("bootstrap: %v", err)
	}
	srv := api.New(st, cfg.Secret)
	srv.SetUpdateURL(cfg.UpdateURL)
	if err := srv.SetSiteFeed(cfg.SiteFeed); err != nil {
		log.Fatalf("%v", err)
	}
	srv.StartScheduler()
	srv.StartAutoUpdater()
	ui := web.UI() // embedded html/css/js
	log.Printf("KGPanel %s listening on %s (data: %s)", version.Version, cfg.Listen, cfg.Data)
	if err := http.ListenAndServe(cfg.Listen, srv.Handler(ui)); err != nil {
		log.Printf("exiting: %v", err)
		os.Exit(1)
	}
}
