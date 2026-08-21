package db

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/edgeone/blob"
	edgeonestate "github.com/OpenListTeam/OpenList/v4/internal/edgeone/state"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

type edgeOneMemoryObjects struct {
	mu       sync.Mutex
	objects  map[string][]byte
	versions map[string]int
	modified map[string]time.Time
}

func newEdgeOneMemoryObjects() *edgeOneMemoryObjects {
	return &edgeOneMemoryObjects{objects: make(map[string][]byte), versions: make(map[string]int), modified: make(map[string]time.Time)}
}

func (m *edgeOneMemoryObjects) Put(_ context.Context, key string, value []byte, options blob.PutOptions) (string, error) {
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

func (m *edgeOneMemoryObjects) Get(_ context.Context, key string) ([]byte, http.Header, error) {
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

func (m *edgeOneMemoryObjects) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, key)
	delete(m.modified, key)
	return nil
}

func (m *edgeOneMemoryObjects) List(_ context.Context, prefix string) ([]blob.ObjectInfo, time.Time, error) {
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

func initEdgeOneTestDB(t *testing.T) {
	t.Helper()
	objects := newEdgeOneMemoryObjects()
	store, err := edgeonestate.New(objects, edgeonestate.Config{
		ContentType: "application/octet-stream",
		Settle:      time.Microsecond,
		RetryMin:    time.Microsecond,
		RetryMax:    time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := InitEdgeOne(store); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { edgeOne = nil })
}

func TestEdgeOneUserSecretsRoundTrip(t *testing.T) {
	initEdgeOneTestDB(t)
	user := &model.User{
		Username:  "edgeone-admin",
		PwdHash:   "hash",
		Salt:      "salt",
		OtpSecret: "otp",
		Authn:     "[credential]",
		Role:      model.ADMIN,
	}
	if err := CreateUser(user); err != nil {
		t.Fatal(err)
	}
	got, err := GetUserByName("edgeone-admin")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID == 0 || got.PwdHash != user.PwdHash || got.Salt != user.Salt || got.OtpSecret != user.OtpSecret || got.Authn != user.Authn {
		t.Fatalf("secret fields did not round-trip: %#v", got)
	}
}

func TestEdgeOneStorageAndSettingsCRUD(t *testing.T) {
	initEdgeOneTestDB(t)
	first := &model.Storage{MountPath: "/b", Order: 2, Driver: "WebDav", Addition: "secret-token"}
	second := &model.Storage{MountPath: "/a", Order: 1, Driver: "S3"}
	if err := CreateStorage(first); err != nil {
		t.Fatal(err)
	}
	if err := CreateStorage(second); err != nil {
		t.Fatal(err)
	}
	storages, count, err := GetStorages(1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 || len(storages) != 2 || storages[0].MountPath != "/a" || storages[1].Addition != "secret-token" {
		t.Fatalf("unexpected storages: %#v", storages)
	}
	item := &model.SettingItem{Key: "site_title", Value: "EdgeOne", Group: model.SITE}
	if err := SaveSettingItem(item); err != nil {
		t.Fatal(err)
	}
	got, err := GetSettingItemByKey(item.Key)
	if err != nil || got.Value != item.Value {
		t.Fatalf("setting = %#v, err = %v", got, err)
	}
}

func TestEdgeOneConcurrentUserCreatesAllocateUniqueIDs(t *testing.T) {
	initEdgeOneTestDB(t)
	const count = 20
	var wg sync.WaitGroup
	users := make([]model.User, count)
	errs := make(chan error, count)
	for i := range users {
		users[i].Username = "user-" + string(rune('a'+i))
		wg.Add(1)
		go func(user *model.User) {
			defer wg.Done()
			errs <- CreateUser(user)
		}(&users[i])
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	ids := make([]int, 0, count)
	for i := range users {
		ids = append(ids, int(users[i].ID))
	}
	sort.Ints(ids)
	for i, id := range ids {
		if id != i+1 {
			t.Fatalf("allocated IDs = %v", ids)
		}
	}
}

func TestImportEdgeOneSnapshotPreservesIDsAndRejectsOverwrite(t *testing.T) {
	initEdgeOneTestDB(t)
	snapshot := EdgeOneSnapshot{
		Users:    []model.User{{ID: 41, Username: "migrated", PwdHash: "hash"}},
		Storages: []model.Storage{{ID: 9, MountPath: "/", Driver: "WebDav"}},
	}
	if err := ImportEdgeOneSnapshot(snapshot, false); err != nil {
		t.Fatal(err)
	}
	created := &model.User{Username: "next"}
	if err := CreateUser(created); err != nil {
		t.Fatal(err)
	}
	if created.ID != 42 {
		t.Fatalf("new user ID = %d, want 42", created.ID)
	}
	if err := ImportEdgeOneSnapshot(snapshot, false); err == nil {
		t.Fatal("second import unexpectedly overwrote a non-empty database")
	}
}

func TestResetEdgeOneAdmin(t *testing.T) {
	initEdgeOneTestDB(t)
	admin := model.User{ID: 1, Username: "admin", Salt: "existing-salt", Role: model.ADMIN}
	admin.SetPassword("old-password")
	if err := ImportEdgeOneSnapshot(EdgeOneSnapshot{Users: []model.User{admin}}, false); err != nil {
		t.Fatal(err)
	}
	if err := ResetEdgeOneAdmin("new-admin", "new-password"); err != nil {
		t.Fatal(err)
	}
	got, err := GetUserByName("new-admin")
	if err != nil {
		t.Fatal(err)
	}
	if err := got.ValidateRawPassword("new-password"); err != nil {
		t.Fatalf("new password was not accepted: %v", err)
	}
}
