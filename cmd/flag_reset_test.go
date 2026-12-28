package cmd

import (
	"context"
	"sync"
	"testing"
)

// Fixture for tests that invoke individual command handlers directly.
var app = newApplication()

func TestIndependentInvocations(t *testing.T) {
	var wg sync.WaitGroup
	for _, alias := range []string{"first", "second"} {
		dir := t.TempDir()
		wg.Go(func() {
			instance := newApplication()
			if err := instance.execute(context.Background(), []string{"--client-id", alias, "--config-dir", dir, "init"}); err != nil {
				t.Error(err)
				return
			}
			if instance.deps.Store.Dir != dir || instance.flagClientID != alias {
				t.Errorf("flags leaked for %s", alias)
			}
		})
	}
	wg.Wait()
}
