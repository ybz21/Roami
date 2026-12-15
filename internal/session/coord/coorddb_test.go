package sessioncoord

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestOpenContextConcurrentInit(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	for round := range 10 {
		path := filepath.Join(t.TempDir(), "session-host.db")
		const workers = 16
		start := make(chan struct{})
		errs := make(chan error, workers)
		var wg sync.WaitGroup
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				db, err := OpenContext(ctx, path)
				if err != nil {
					errs <- err
					return
				}
				_, err = db.Pointer()
				_ = db.Close()
				if err != nil {
					errs <- err
				}
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("round %d: concurrent OpenContext failed: %v", round, err)
		}
	}
}
