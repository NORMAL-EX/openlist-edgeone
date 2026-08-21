package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/edgeone/blob"
)

type memoryObjectStore struct {
	mu       sync.Mutex
	objects  map[string][]byte
	versions map[string]int
	modified map[string]time.Time
}

func newMemoryObjectStore() *memoryObjectStore {
	return &memoryObjectStore{objects: make(map[string][]byte), versions: make(map[string]int), modified: make(map[string]time.Time)}
}

func (m *memoryObjectStore) Put(_ context.Context, key string, value []byte, options blob.PutOptions) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.objects[key]; exists && options.OnlyIfNew {
		return "", blob.ErrPrecondition
	}
	if options.IfMatch != "" && options.IfMatch != fmt.Sprintf("\"%d\"", m.versions[key]) {
		return "", blob.ErrPrecondition
	}
	m.versions[key]++
	m.objects[key] = append([]byte(nil), value...)
	m.modified[key] = time.Now().UTC()
	return fmt.Sprintf("\"%d\"", m.versions[key]), nil
}

func (m *memoryObjectStore) Get(_ context.Context, key string) ([]byte, http.Header, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	value, exists := m.objects[key]
	if !exists {
		return nil, nil, blob.ErrNotFound
	}
	headers := make(http.Header)
	headers.Set("ETag", fmt.Sprintf("\"%d\"", m.versions[key]))
	return append([]byte(nil), value...), headers, nil
}

func (m *memoryObjectStore) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, key)
	delete(m.modified, key)
	return nil
}

func (m *memoryObjectStore) List(_ context.Context, prefix string) ([]blob.ObjectInfo, time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	objects := make([]blob.ObjectInfo, 0)
	for key, value := range m.objects {
		if strings.HasPrefix(key, prefix) {
			objects = append(objects, blob.ObjectInfo{Key: key, LastModified: m.modified[key], Size: int64(len(value))})
		}
	}
	return objects, time.Now().UTC(), nil
}

func TestConcurrentUpdatesAreSerialized(t *testing.T) {
	objects := newMemoryObjectStore()
	store, err := New(objects, Config{Settle: time.Microsecond, RetryMin: time.Microsecond, RetryMax: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	const writers = 50
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := store.Update(context.Background(), func(current []byte) ([]byte, error) {
				value := 0
				if len(current) > 0 {
					if err := json.Unmarshal(current, &value); err != nil {
						return nil, err
					}
				}
				return json.Marshal(value + 1)
			})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	body, err := store.Read(context.Background())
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

func TestMutationFailureDoesNotWrite(t *testing.T) {
	objects := newMemoryObjectStore()
	store, err := New(objects, Config{Settle: time.Microsecond})
	if err != nil {
		t.Fatal(err)
	}
	want := errors.New("stop")
	err = store.Update(context.Background(), func([]byte) ([]byte, error) { return nil, want })
	if !errors.Is(err, want) {
		t.Fatalf("Update() error = %v, want %v", err, want)
	}
	if _, exists := objects.objects[store.config.StateKey]; exists {
		t.Fatal("state was written after mutation failure")
	}
}
