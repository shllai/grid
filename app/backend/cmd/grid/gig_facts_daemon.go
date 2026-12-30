package main

import (
	"context"

	"grid/internal/gigfacts"
	"grid/internal/serverboot"
)

var gigFactsStore = gigfacts.NewStore()

var chatLocator = gigfacts.NewChatLocator(gigFactsStore.Get)

func startGigFacts(ctx context.Context) {
	(&serverboot.GigFactsRuntime{
		Store:       gigFactsStore,
		ChatLocator: chatLocator,
	}).Start(ctx)
}
