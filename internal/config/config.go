package config

import (
	"os"

	"gopkg.in/yaml.v3"
)

type Target struct {
	Name string `yaml:"name"`
	URL  string `yaml:"url"`
}

type Telegram struct {
	Enabled  bool   `yaml:"enabled"`
	BotToken string `yaml:"bot_token"`
	ChatID   string `yaml:"chat_id"`
}

type Metrics struct {
	Enabled              bool    `yaml:"enabled"`
	URL                  string  `yaml:"url"`
	ThresholdCount       int     `yaml:"threshold_count"`
	ThresholdPercent     float64 `yaml:"threshold_percent"`
	AlertCooldownSeconds int     `yaml:"alert_cooldown_seconds"`
}

type Config struct {
	CheckIntervalSeconds  int      `yaml:"check_interval_seconds"`
	RequestTimeoutSeconds int      `yaml:"request_timeout_seconds"`
	Telegram              Telegram `yaml:"telegram"`
	Metrics               Metrics  `yaml:"metrics"`
	Targets               []Target `yaml:"targets"`
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}

	return &cfg, nil
}
