package main

import (
	"context"
	"flag"
	"os"

	"github.com/rs/zerolog/log"

	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/app"
)

var (
	configPath = flag.String("config", "/config.yaml", "Path to config file")
)

func main() {
	flag.Parse()

	// Create and run the application
	application, err := app.New(*configPath)
	if err != nil {
		log.Fatal().Err(err).Msg("failed to create application")
	}

	ctx := context.Background()
	if err := application.Run(ctx); err != nil {
		log.Error().Err(err).Msg("application error")
		os.Exit(1)
	}
}
