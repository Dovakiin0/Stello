package config

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	Addr        string
	DataDir     string
	BaseURL     string
	MasterKey   string
	ShowVersion bool
}

func Load(args []string) (Config, error) {
	cfg := Config{
		Addr:      envOr("STELLO_ADDR", ":8080"),
		DataDir:   envOr("STELLO_DATA_DIR", "./data"),
		BaseURL:   strings.TrimRight(os.Getenv("STELLO_BASE_URL"), "/"),
		MasterKey: strings.TrimSpace(os.Getenv("STELLO_MASTER_KEY")),
	}

	fs := flag.NewFlagSet("stello", flag.ContinueOnError)
	fs.StringVar(&cfg.Addr, "addr", cfg.Addr, "HTTP listen address")
	fs.StringVar(&cfg.DataDir, "data-dir", cfg.DataDir, "Data directory for SQLite, master key, and cloned repos")
	fs.StringVar(&cfg.BaseURL, "base-url", cfg.BaseURL, "Public base URL for webhook links")
	fs.BoolVar(&cfg.ShowVersion, "version", false, "Print version and exit")
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	absDataDir, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		return Config{}, err
	}
	cfg.DataDir = absDataDir
	return cfg, nil
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
