package state

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/edgeone/blob"
)

const defaultMaxStateSize = 25 << 20

type ObjectStore interface {
	Put(ctx context.Context, key string, value []byte, options blob.PutOptions) (string, error)
	Get(ctx context.Context, key string) ([]byte, http.Header, error)
	Delete(ctx context.Context, key string) error
	List(ctx context.Context, prefix string) ([]blob.ObjectInfo, time.Time, error)
}

type Config struct {
	StateKey     string
	LockPrefix   string
	ContentType  string
	Lease        time.Duration
	Settle       time.Duration
	RetryMin     time.Duration
	RetryMax     time.Duration
	MaxStateSize int
	Now          func() time.Time
}

type Store struct {
	objects ObjectStore
	config  Config
}

func New(objects ObjectStore, config Config) (*Store, error) {
	if objects == nil {
		return nil, errors.New("edgeone state: object store is required")
	}
	if config.StateKey == "" {
		config.StateKey = "database/openlist.gob"
	}
	if config.LockPrefix == "" {
		config.LockPrefix = "database/write-queue/"
	}
	if !strings.HasSuffix(config.LockPrefix, "/") {
		config.LockPrefix += "/"
	}
	if config.ContentType == "" {
		config.ContentType = "application/json"
	}
	if config.Lease == 0 {
		config.Lease = 3 * time.Minute
	}
	if config.Lease < 2*time.Minute {
		return nil, errors.New("edgeone state: lease must cover the 120 second function runtime")
	}
	if config.Settle == 0 {
		config.Settle = 2 * time.Second
	}
	if config.RetryMin == 0 {
		config.RetryMin = 25 * time.Millisecond
	}
	if config.RetryMax == 0 {
		config.RetryMax = time.Second
	}
	if config.RetryMax < config.RetryMin {
		return nil, errors.New("edgeone state: retry maximum is smaller than retry minimum")
	}
	if config.MaxStateSize == 0 {
		config.MaxStateSize = defaultMaxStateSize
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	return &Store{objects: objects, config: config}, nil
}

func (s *Store) Read(ctx context.Context) ([]byte, error) {
	body, _, err := s.objects.Get(ctx, s.config.StateKey)
	if errors.Is(err, blob.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return body, nil
}

func (s *Store) Update(ctx context.Context, mutate func(current []byte) ([]byte, error)) error {
	if mutate == nil {
		return errors.New("edgeone state: mutate function is required")
	}
	lockKey, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = s.objects.Delete(context.WithoutCancel(ctx), lockKey) }()

	current, _, err := s.objects.Get(ctx, s.config.StateKey)
	if errors.Is(err, blob.ErrNotFound) {
		current = nil
	} else if err != nil {
		return fmt.Errorf("edgeone state: read current state: %w", err)
	}
	next, err := mutate(append([]byte(nil), current...))
	if err != nil {
		return err
	}
	if len(next) > s.config.MaxStateSize {
		return fmt.Errorf("edgeone state: state size %d exceeds limit %d", len(next), s.config.MaxStateSize)
	}
	if _, err := s.objects.Put(ctx, s.config.StateKey, next, blob.PutOptions{ContentType: s.config.ContentType}); err != nil {
		return fmt.Errorf("edgeone state: write state: %w", err)
	}
	return nil
}

type queueRecord struct {
	Token string `json:"token"`
}

func (s *Store) acquire(ctx context.Context) (string, error) {
	token, err := randomToken()
	if err != nil {
		return "", fmt.Errorf("edgeone state: create queue token: %w", err)
	}
	key := s.config.LockPrefix + token + ".lock"
	body, _ := json.Marshal(queueRecord{Token: token})
	if _, err := s.objects.Put(ctx, key, body, blob.PutOptions{ContentType: "application/json"}); err != nil {
		return "", fmt.Errorf("edgeone state: join write queue: %w", err)
	}
	owned := true
	defer func() {
		if owned {
			_ = s.objects.Delete(context.WithoutCancel(ctx), key)
		}
	}()
	if err := waitContext(ctx, s.config.Settle); err != nil {
		return "", fmt.Errorf("edgeone state: settle write queue: %w", err)
	}

	delay := s.config.RetryMin
	for {
		objects, serverNow, err := s.objects.List(ctx, s.config.LockPrefix)
		if err != nil {
			return "", fmt.Errorf("edgeone state: inspect write queue: %w", err)
		}
		removedStale := false
		active := objects[:0]
		for _, object := range objects {
			if object.Key != key && serverNow.Sub(object.LastModified) > s.config.Lease {
				if err := s.objects.Delete(ctx, object.Key); err != nil {
					return "", fmt.Errorf("edgeone state: remove stale queue entry: %w", err)
				}
				removedStale = true
				continue
			}
			active = append(active, object)
		}
		if removedStale {
			continue
		}
		sort.Slice(active, func(i, j int) bool {
			if active[i].LastModified.Equal(active[j].LastModified) {
				return active[i].Key < active[j].Key
			}
			return active[i].LastModified.Before(active[j].LastModified)
		})
		if len(active) > 0 && active[0].Key == key {
			owned = false
			return key, nil
		}
		if err := waitContext(ctx, delay); err != nil {
			return "", fmt.Errorf("edgeone state: wait in write queue: %w", err)
		}
		delay = min(delay*2, s.config.RetryMax)
	}
}

func waitContext(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func randomToken() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}
