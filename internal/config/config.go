package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

type Config struct {
	Token      string
	GuildID    string
	WebAddr    string
	WebBaseURL string
	DataPath   string
}

func Load() (Config, error) {
	if err := loadDotEnv(".env"); err != nil {
		return Config{}, fmt.Errorf("load .env: %w", err)
	}

	token := strings.TrimSpace(os.Getenv("DISCORD_TOKEN"))
	if token == "" {
		return Config{}, errors.New("DISCORD_TOKEN environment variable is required")
	}

	webAddr := strings.TrimSpace(os.Getenv("WEB_ADDR"))
	if webAddr == "" {
		webAddr = ":8080"
	}

	webBaseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("WEB_BASE_URL")), "/")
	if webBaseURL == "" {
		webBaseURL = "http://localhost:8080"
	}

	dataPath := strings.TrimSpace(os.Getenv("DATA_PATH"))
	if dataPath == "" {
		dataPath = "data/bot.db"
	}

	return Config{
		Token:      token,
		GuildID:    strings.TrimSpace(os.Getenv("DISCORD_GUILD_ID")),
		WebAddr:    webAddr,
		WebBaseURL: webBaseURL,
		DataPath:   dataPath,
	}, nil
}
