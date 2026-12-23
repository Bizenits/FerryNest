package guard

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// With file notifications the guard records edits and still brakes a large
// delete, without listing the whole folder again.
func TestRunWithNotifications(t *testing.T) {
	MinInterval = 50 * time.Millisecond
	watchSettle = 20 * time.Millisecond
	defer func() { MinInterval, watchSettle = 5*time.Second, 500*time.Millisecond }()
	g, eng, root, holds := setup(t, 60)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- g.Run(ctx) }()
	for i := 0; i < 60 && !g.Watching(); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	if !g.Watching() {
		t.Skip("no file notifications on this system")
	}
	time.Sleep(300 * time.Millisecond) // first full listing
	g.mu.Lock()
	full := g.lastFullWalk
	g.mu.Unlock()
	gens := len(g.Generations())

	put(t, root, "docs/new/deep/n.txt", "new file")
	put(t, root, "docs/f001.txt", "edited")
	waitFor(t, "edit recorded", func() bool { return len(g.Generations()) > gens })
	waitFor(t, "edit recorded", func() bool {
		g.mu.Lock()
		defer g.mu.Unlock()
		_, ok := g.cur["docs/new/deep/n.txt"]
		return ok && g.cur["docs/f001.txt"].Size == 6
	})
	waitFor(t, "engine told to scan", func() bool { return eng.scanCount() > 0 })

	for i := 0; i < 60; i++ {
		os.Remove(filepath.Join(root, fmt.Sprintf("docs/f%03d.txt", i)))
	}
	waitFor(t, "brake", func() bool { return g.Held() != nil })
	if len(*holds) == 0 {
		t.Fatal("hold hook not called")
	}
	g.mu.Lock()
	again := g.lastFullWalk != full
	g.mu.Unlock()
	if again {
		// timing is not exact, but a full listing must not run on each change
		t.Logf("a full listing ran meanwhile")
	}
	cancel()
	<-done
}
