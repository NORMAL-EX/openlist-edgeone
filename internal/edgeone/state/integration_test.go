package state

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/edgeone/blob"
)

// TestIntegrationDistributedQueue verifies that independent writers serialize
// through unique queue objects in a real EdgeOne Blob store.
func TestIntegrationDistributedQueue(t *testing.T) {
	if os.Getenv("EDGEONE_BLOB_INTEGRATION") != "1" {
		t.Skip("set EDGEONE_BLOB_INTEGRATION=1 to test a real EdgeOne Blob store")
	}
	objects, err := blob.NewFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	root := fmt.Sprintf("integration-tests/queue-%d/", time.Now().UnixNano())
	stateKey := root + "state.json"
	lockPrefix := root + "locks/"
	store, err := New(objects, Config{
		StateKey:   stateKey,
		LockPrefix: lockPrefix,
		RetryMin:   20 * time.Millisecond,
		RetryMax:   200 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = objects.Delete(cleanupCtx, stateKey)
		locks, _, _ := objects.List(cleanupCtx, lockPrefix)
		for _, lock := range locks {
			_ = objects.Delete(cleanupCtx, lock.Key)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	const writers = 8
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- store.Update(ctx, func(current []byte) ([]byte, error) {
				value := 0
				if len(current) > 0 {
					if err := json.Unmarshal(current, &value); err != nil {
						return nil, err
					}
				}
				return json.Marshal(value + 1)
			})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	body, err := store.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got int
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got != writers {
		t.Fatalf("state = %d, want %d", got, writers)
	}
}
