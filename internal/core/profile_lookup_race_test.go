package core

import (
	"sync"
	"testing"

	"github.com/Podiom/Podiom/internal/config"
	"github.com/Podiom/Podiom/internal/store"
)

// Profile lookups must not race SetProfiles, which replaces the profile map
// at runtime. Run with -race.
func TestProfileLookupDoesNotRaceSetProfiles(t *testing.T) {
	c, cleanup := newTestCore(t)
	defer cleanup()
	profiles := []config.Profile{{Name: "work", Provider: config.ProviderClaude}}
	c.SetProfiles(profiles)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 500; i++ {
			c.SetProfiles(profiles)
		}
	}()
	for i := 0; i < 500; i++ {
		if _, _, err := c.resolveFallbackTarget(store.Agent{}, "work"); err != nil {
			t.Errorf("lookup: %v", err)
		}
	}
	wg.Wait()
}
