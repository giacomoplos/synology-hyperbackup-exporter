package config

import (
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	URL           *url.URL
	Username      string
	Password      string
	CAFile        string
	Location      *time.Location
	Interval      time.Duration
	HTTPTimeout   time.Duration
	ListenAddress string
	LogLevel      slog.Level
}

func Load() (Config, error) {
	var cfg Config
	origin, err := url.Parse(os.Getenv("DSM_URL"))
	if err != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil ||
		(origin.EscapedPath() != "" && origin.EscapedPath() != "/") ||
		origin.RawQuery != "" || origin.ForceQuery || strings.Contains(os.Getenv("DSM_URL"), "#") {
		return cfg, fmt.Errorf("DSM_URL must be an HTTPS origin without credentials, path, query or fragment")
	}
	if port := origin.Port(); port != "" {
		if value, err := strconv.ParseUint(port, 10, 16); err != nil || value == 0 {
			return cfg, fmt.Errorf("DSM_URL must use a valid TCP port")
		}
	}
	cfg.URL = origin

	cfg.Username = os.Getenv("DSM_USERNAME")
	if strings.TrimSpace(cfg.Username) == "" {
		return cfg, fmt.Errorf("DSM_USERNAME is required")
	}
	cfg.Password = os.Getenv("DSM_PASSWORD")
	if cfg.Password == "" {
		return cfg, fmt.Errorf("DSM_PASSWORD is required")
	}

	cfg.CAFile = os.Getenv("DSM_CA_FILE")
	zone := env("DSM_TIMEZONE", "Europe/Rome")
	cfg.Location, err = time.LoadLocation(zone)
	if err != nil || zone == "Local" {
		return cfg, fmt.Errorf("DSM_TIMEZONE must name an IANA timezone, for example Europe/Rome")
	}

	cfg.Interval, err = duration("SCRAPE_INTERVAL", "5m")
	if err != nil {
		return cfg, err
	}
	cfg.HTTPTimeout, err = duration("HTTP_TIMEOUT", "15s")
	if err != nil {
		return cfg, err
	}
	cfg.ListenAddress = env("LISTEN_ADDRESS", ":9771")
	_, port, err := net.SplitHostPort(cfg.ListenAddress)
	if err != nil {
		return cfg, fmt.Errorf("LISTEN_ADDRESS must be host:port or :port")
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return cfg, fmt.Errorf("LISTEN_ADDRESS must use a numeric TCP port")
	}
	if err := cfg.LogLevel.UnmarshalText([]byte(env("LOG_LEVEL", "info"))); err != nil {
		return cfg, fmt.Errorf("LOG_LEVEL must be debug, info, warn or error")
	}
	switch cfg.LogLevel {
	case slog.LevelDebug, slog.LevelInfo, slog.LevelWarn, slog.LevelError:
	default:
		return cfg, fmt.Errorf("LOG_LEVEL must be debug, info, warn or error")
	}
	return cfg, nil
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func duration(key, fallback string) (time.Duration, error) {
	d, err := time.ParseDuration(env(key, fallback))
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s must be a positive Go duration, for example %s", key, fallback)
	}
	return d, nil
}
