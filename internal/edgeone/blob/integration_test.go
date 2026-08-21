package blob

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// TestIntegrationStrongList is opt-in because it creates and removes two small
// objects in a real EdgeOne Blob store. It never touches the database prefix.
func TestIntegrationStrongList(t *testing.T) {
	if os.Getenv("EDGEONE_BLOB_INTEGRATION") != "1" {
		t.Skip("set EDGEONE_BLOB_INTEGRATION=1 to test a real EdgeOne Blob store")
	}
	client, err := NewFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	prefix := fmt.Sprintf("integration-tests/list-%d/", time.Now().UnixNano())
	keys := []string{prefix + "a.txt", prefix + "b.txt"}
	for _, key := range keys {
		if _, err := client.Put(ctx, key, []byte(key), PutOptions{ContentType: "text/plain"}); err != nil {
			t.Fatalf("create %s: %v", key, err)
		}
	}
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		for _, key := range keys {
			if err := client.Delete(cleanupCtx, key); err != nil {
				t.Errorf("cleanup %s: %v", key, err)
			}
		}
	}()

	objects, serverTime, err := client.List(ctx, prefix)
	if err != nil {
		t.Fatalf("list objects: %v", err)
	}
	if serverTime.IsZero() {
		t.Fatal("list response has no server time")
	}
	seen := make(map[string]bool)
	for _, object := range objects {
		seen[object.Key] = true
		if object.LastModified.IsZero() {
			t.Errorf("%s has no LastModified", object.Key)
		}
	}
	for _, key := range keys {
		if !seen[key] {
			t.Errorf("list did not return %s", key)
		}
	}
}
