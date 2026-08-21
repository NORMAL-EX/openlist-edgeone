package db

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/internal/edgeone/state"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"gorm.io/gorm"
)

const edgeOneStateVersion = 1

var edgeOne *edgeOneRepository

type edgeOneRepository struct {
	store *state.Store
}

type edgeOneDatabaseState struct {
	Version     int
	NextIDs     map[string]uint
	Storages    []model.Storage
	Users       []model.User
	Metas       []model.Meta
	Settings    []model.SettingItem
	SearchNodes []model.SearchNode
	Tasks       []model.TaskItem
	SSHKeys     []model.SSHPublicKey
	Sharings    []model.SharingDB
}

type EdgeOneSnapshot struct {
	Storages    []model.Storage
	Users       []model.User
	Metas       []model.Meta
	Settings    []model.SettingItem
	SearchNodes []model.SearchNode
	Tasks       []model.TaskItem
	SSHKeys     []model.SSHPublicKey
	Sharings    []model.SharingDB
}

func InitEdgeOne(store *state.Store) error {
	repository := &edgeOneRepository{store: store}
	if err := repository.update(func(database *edgeOneDatabaseState) error {
		if database.Version == 0 {
			database.Version = edgeOneStateVersion
		}
		if database.Version != edgeOneStateVersion {
			return fmt.Errorf("unsupported EdgeOne database state version: %d", database.Version)
		}
		if database.NextIDs == nil {
			database.NextIDs = make(map[string]uint)
		}
		return nil
	}); err != nil {
		return err
	}
	edgeOne = repository
	return nil
}

func IsEdgeOne() bool {
	return edgeOne != nil
}

func ImportEdgeOneSnapshot(snapshot EdgeOneSnapshot, overwrite bool) error {
	if edgeOne == nil {
		return errors.New("EdgeOne Blob database is not initialized")
	}
	return edgeOne.update(func(database *edgeOneDatabaseState) error {
		if !overwrite && !edgeOneDatabaseEmpty(database) {
			return errors.New("EdgeOne Blob database is not empty")
		}
		database.Version = edgeOneStateVersion
		database.NextIDs = make(map[string]uint)
		database.Storages = append([]model.Storage(nil), snapshot.Storages...)
		database.Users = append([]model.User(nil), snapshot.Users...)
		database.Metas = append([]model.Meta(nil), snapshot.Metas...)
		database.Settings = append([]model.SettingItem(nil), snapshot.Settings...)
		database.SearchNodes = append([]model.SearchNode(nil), snapshot.SearchNodes...)
		database.Tasks = append([]model.TaskItem(nil), snapshot.Tasks...)
		database.SSHKeys = append([]model.SSHPublicKey(nil), snapshot.SSHKeys...)
		database.Sharings = append([]model.SharingDB(nil), snapshot.Sharings...)
		rebuildEdgeOneIDs(database)
		return nil
	})
}

func ResetEdgeOneAdmin(username, password string) error {
	if edgeOne == nil {
		return errors.New("EdgeOne Blob database is not initialized")
	}
	if username == "" || password == "" {
		return errors.New("EdgeOne administrator username and password are required")
	}
	return edgeOne.update(func(database *edgeOneDatabaseState) error {
		adminIndex := -1
		for index := range database.Users {
			if database.Users[index].Role == model.ADMIN {
				adminIndex = index
			}
			if database.Users[index].Username == username && database.Users[index].Role != model.ADMIN {
				return fmt.Errorf("username %q is already used by a non-administrator", username)
			}
		}
		if adminIndex < 0 {
			return errors.New("administrator was not found in EdgeOne Blob database")
		}
		database.Users[adminIndex].Username = username
		database.Users[adminIndex].SetPassword(password)
		return nil
	})
}

func edgeOneDatabaseEmpty(database *edgeOneDatabaseState) bool {
	return len(database.Storages) == 0 &&
		len(database.Users) == 0 &&
		len(database.Metas) == 0 &&
		len(database.Settings) == 0 &&
		len(database.SearchNodes) == 0 &&
		len(database.Tasks) == 0 &&
		len(database.SSHKeys) == 0 &&
		len(database.Sharings) == 0
}

func rebuildEdgeOneIDs(database *edgeOneDatabaseState) {
	for i := range database.Storages {
		nextEdgeOneID(database, "storages", database.Storages[i].ID)
	}
	for i := range database.Users {
		nextEdgeOneID(database, "users", database.Users[i].ID)
	}
	for i := range database.Metas {
		nextEdgeOneID(database, "metas", database.Metas[i].ID)
	}
	for i := range database.SSHKeys {
		nextEdgeOneID(database, "ssh_keys", database.SSHKeys[i].ID)
	}
}

func (r *edgeOneRepository) read(operation func(*edgeOneDatabaseState) error) error {
	body, err := r.store.Read(context.Background())
	if err != nil {
		return err
	}
	database, err := decodeEdgeOneState(body)
	if err != nil {
		return err
	}
	return operation(database)
}

func (r *edgeOneRepository) update(operation func(*edgeOneDatabaseState) error) error {
	return r.store.Update(context.Background(), func(current []byte) ([]byte, error) {
		database, err := decodeEdgeOneState(current)
		if err != nil {
			return nil, err
		}
		if err := operation(database); err != nil {
			return nil, err
		}
		return encodeEdgeOneState(database)
	})
}

func decodeEdgeOneState(body []byte) (*edgeOneDatabaseState, error) {
	if len(body) == 0 {
		return &edgeOneDatabaseState{Version: edgeOneStateVersion, NextIDs: make(map[string]uint)}, nil
	}
	var database edgeOneDatabaseState
	if err := gob.NewDecoder(bytes.NewReader(body)).Decode(&database); err != nil {
		return nil, fmt.Errorf("decode EdgeOne database state: %w", err)
	}
	if database.Version != edgeOneStateVersion {
		return nil, fmt.Errorf("unsupported EdgeOne database state version: %d", database.Version)
	}
	if database.NextIDs == nil {
		database.NextIDs = make(map[string]uint)
	}
	return &database, nil
}

func encodeEdgeOneState(database *edgeOneDatabaseState) ([]byte, error) {
	var output bytes.Buffer
	if err := gob.NewEncoder(&output).Encode(database); err != nil {
		return nil, fmt.Errorf("encode EdgeOne database state: %w", err)
	}
	return output.Bytes(), nil
}

func nextEdgeOneID(database *edgeOneDatabaseState, kind string, requested uint) uint {
	if requested > 0 {
		if requested > database.NextIDs[kind] {
			database.NextIDs[kind] = requested
		}
		return requested
	}
	database.NextIDs[kind]++
	return database.NextIDs[kind]
}

func pageEdgeOne[T any](items []T, pageIndex, pageSize int) []T {
	if pageIndex < 1 {
		pageIndex = 1
	}
	if pageSize <= 0 {
		return []T{}
	}
	start := (pageIndex - 1) * pageSize
	if start >= len(items) {
		return []T{}
	}
	end := min(start+pageSize, len(items))
	return append([]T(nil), items[start:end]...)
}

func (r *edgeOneRepository) getUser(match func(model.User) bool) (*model.User, error) {
	var result *model.User
	err := r.read(func(database *edgeOneDatabaseState) error {
		for i := range database.Users {
			if match(database.Users[i]) {
				value := database.Users[i]
				result = &value
				return nil
			}
		}
		return gorm.ErrRecordNotFound
	})
	return result, err
}

func (r *edgeOneRepository) getUserByRole(role int) (*model.User, error) {
	return r.getUser(func(user model.User) bool { return user.Role == role })
}

func (r *edgeOneRepository) getUserByName(username string) (*model.User, error) {
	return r.getUser(func(user model.User) bool { return user.Username == username })
}

func (r *edgeOneRepository) getUserBySSOID(ssoID string) (*model.User, error) {
	return r.getUser(func(user model.User) bool { return user.SsoID == ssoID })
}

func (r *edgeOneRepository) getUserByID(id uint) (*model.User, error) {
	return r.getUser(func(user model.User) bool { return user.ID == id })
}

func (r *edgeOneRepository) createUser(user *model.User) error {
	original := *user
	var assigned uint
	err := r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.Users {
			if database.Users[i].Username == original.Username || (original.ID != 0 && database.Users[i].ID == original.ID) {
				return gorm.ErrDuplicatedKey
			}
		}
		candidate := original
		candidate.ID = nextEdgeOneID(database, "users", original.ID)
		assigned = candidate.ID
		database.Users = append(database.Users, candidate)
		return nil
	})
	if err == nil {
		user.ID = assigned
	}
	return err
}

func (r *edgeOneRepository) updateUser(user *model.User) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.Users {
			if database.Users[i].ID != user.ID && database.Users[i].Username == user.Username {
				return gorm.ErrDuplicatedKey
			}
		}
		for i := range database.Users {
			if database.Users[i].ID == user.ID {
				database.Users[i] = *user
				return nil
			}
		}
		return gorm.ErrRecordNotFound
	})
}

func (r *edgeOneRepository) getUsers(pageIndex, pageSize int) ([]model.User, int64, error) {
	var result []model.User
	var count int64
	err := r.read(func(database *edgeOneDatabaseState) error {
		users := append([]model.User(nil), database.Users...)
		sort.Slice(users, func(i, j int) bool { return users[i].ID < users[j].ID })
		count = int64(len(users))
		result = pageEdgeOne(users, pageIndex, pageSize)
		return nil
	})
	return result, count, err
}

func (r *edgeOneRepository) deleteUser(id uint) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.Users {
			if database.Users[i].ID == id {
				database.Users = append(database.Users[:i], database.Users[i+1:]...)
				return nil
			}
		}
		return nil
	})
}

func (r *edgeOneRepository) updateUserAuthn(id uint, authn string) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.Users {
			if database.Users[i].ID == id {
				database.Users[i].Authn = authn
				return nil
			}
		}
		return gorm.ErrRecordNotFound
	})
}

func (r *edgeOneRepository) createStorage(storage *model.Storage) error {
	original := *storage
	var assigned uint
	err := r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.Storages {
			if database.Storages[i].MountPath == original.MountPath || (original.ID != 0 && database.Storages[i].ID == original.ID) {
				return gorm.ErrDuplicatedKey
			}
		}
		candidate := original
		candidate.ID = nextEdgeOneID(database, "storages", original.ID)
		assigned = candidate.ID
		database.Storages = append(database.Storages, candidate)
		return nil
	})
	if err == nil {
		storage.ID = assigned
	}
	return err
}

func (r *edgeOneRepository) updateStorage(storage *model.Storage) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.Storages {
			if database.Storages[i].ID != storage.ID && database.Storages[i].MountPath == storage.MountPath {
				return gorm.ErrDuplicatedKey
			}
		}
		for i := range database.Storages {
			if database.Storages[i].ID == storage.ID {
				database.Storages[i] = *storage
				return nil
			}
		}
		return gorm.ErrRecordNotFound
	})
}

func (r *edgeOneRepository) deleteStorage(id uint) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.Storages {
			if database.Storages[i].ID == id {
				database.Storages = append(database.Storages[:i], database.Storages[i+1:]...)
				break
			}
		}
		return nil
	})
}

func sortEdgeOneStorages(storages []model.Storage) {
	sort.SliceStable(storages, func(i, j int) bool {
		if storages[i].Order == storages[j].Order {
			return storages[i].ID < storages[j].ID
		}
		return storages[i].Order < storages[j].Order
	})
}

func (r *edgeOneRepository) getStorages(pageIndex, pageSize int) ([]model.Storage, int64, error) {
	var result []model.Storage
	var count int64
	err := r.read(func(database *edgeOneDatabaseState) error {
		storages := append([]model.Storage(nil), database.Storages...)
		sortEdgeOneStorages(storages)
		count = int64(len(storages))
		result = pageEdgeOne(storages, pageIndex, pageSize)
		return nil
	})
	return result, count, err
}

func (r *edgeOneRepository) getStorage(match func(model.Storage) bool) (*model.Storage, error) {
	var result *model.Storage
	err := r.read(func(database *edgeOneDatabaseState) error {
		for i := range database.Storages {
			if match(database.Storages[i]) {
				value := database.Storages[i]
				result = &value
				return nil
			}
		}
		return gorm.ErrRecordNotFound
	})
	return result, err
}

func (r *edgeOneRepository) getStorageByID(id uint) (*model.Storage, error) {
	return r.getStorage(func(storage model.Storage) bool { return storage.ID == id })
}

func (r *edgeOneRepository) getStorageByMountPath(path string) (*model.Storage, error) {
	return r.getStorage(func(storage model.Storage) bool { return storage.MountPath == path })
}

func (r *edgeOneRepository) getEnabledStorages() ([]model.Storage, error) {
	var result []model.Storage
	err := r.read(func(database *edgeOneDatabaseState) error {
		for i := range database.Storages {
			if !database.Storages[i].Disabled {
				result = append(result, database.Storages[i])
			}
		}
		sortEdgeOneStorages(result)
		return nil
	})
	return result, err
}

func (r *edgeOneRepository) getSettingItems(filter func(model.SettingItem) bool, order bool) ([]model.SettingItem, error) {
	var result []model.SettingItem
	err := r.read(func(database *edgeOneDatabaseState) error {
		for i := range database.Settings {
			if filter == nil || filter(database.Settings[i]) {
				result = append(result, database.Settings[i])
			}
		}
		if order {
			sort.SliceStable(result, func(i, j int) bool { return result[i].Index < result[j].Index })
		}
		return nil
	})
	return result, err
}

func (r *edgeOneRepository) getSettingItem(key string) (*model.SettingItem, error) {
	var result *model.SettingItem
	err := r.read(func(database *edgeOneDatabaseState) error {
		for i := range database.Settings {
			if database.Settings[i].Key == key {
				value := database.Settings[i]
				result = &value
				return nil
			}
		}
		return gorm.ErrRecordNotFound
	})
	return result, err
}

func (r *edgeOneRepository) saveSettingItems(items []model.SettingItem) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		for _, item := range items {
			found := false
			for i := range database.Settings {
				if database.Settings[i].Key == item.Key {
					database.Settings[i] = item
					found = true
					break
				}
			}
			if !found {
				database.Settings = append(database.Settings, item)
			}
		}
		return nil
	})
}

func (r *edgeOneRepository) deleteSettingItem(key string) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.Settings {
			if database.Settings[i].Key == key {
				database.Settings = append(database.Settings[:i], database.Settings[i+1:]...)
				break
			}
		}
		return nil
	})
}

func containsInt(values []int, value int) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func (r *edgeOneRepository) getMeta(match func(model.Meta) bool) (*model.Meta, error) {
	var result *model.Meta
	err := r.read(func(database *edgeOneDatabaseState) error {
		for i := range database.Metas {
			if match(database.Metas[i]) {
				value := database.Metas[i]
				result = &value
				return nil
			}
		}
		return gorm.ErrRecordNotFound
	})
	return result, err
}

func (r *edgeOneRepository) getMetaByPath(path string) (*model.Meta, error) {
	return r.getMeta(func(meta model.Meta) bool { return meta.Path == path })
}

func (r *edgeOneRepository) getMetaByID(id uint) (*model.Meta, error) {
	return r.getMeta(func(meta model.Meta) bool { return meta.ID == id })
}

func (r *edgeOneRepository) createMeta(meta *model.Meta) error {
	original := *meta
	var assigned uint
	err := r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.Metas {
			if database.Metas[i].Path == original.Path || (original.ID != 0 && database.Metas[i].ID == original.ID) {
				return gorm.ErrDuplicatedKey
			}
		}
		candidate := original
		candidate.ID = nextEdgeOneID(database, "metas", original.ID)
		assigned = candidate.ID
		database.Metas = append(database.Metas, candidate)
		return nil
	})
	if err == nil {
		meta.ID = assigned
	}
	return err
}

func (r *edgeOneRepository) updateMeta(meta *model.Meta) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.Metas {
			if database.Metas[i].ID != meta.ID && database.Metas[i].Path == meta.Path {
				return gorm.ErrDuplicatedKey
			}
		}
		for i := range database.Metas {
			if database.Metas[i].ID == meta.ID {
				database.Metas[i] = *meta
				return nil
			}
		}
		return gorm.ErrRecordNotFound
	})
}

func (r *edgeOneRepository) getMetas(pageIndex, pageSize int) ([]model.Meta, int64, error) {
	var result []model.Meta
	var count int64
	err := r.read(func(database *edgeOneDatabaseState) error {
		metas := append([]model.Meta(nil), database.Metas...)
		sort.Slice(metas, func(i, j int) bool { return metas[i].ID < metas[j].ID })
		count = int64(len(metas))
		result = pageEdgeOne(metas, pageIndex, pageSize)
		return nil
	})
	return result, count, err
}

func (r *edgeOneRepository) deleteMeta(id uint) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.Metas {
			if database.Metas[i].ID == id {
				database.Metas = append(database.Metas[:i], database.Metas[i+1:]...)
				break
			}
		}
		return nil
	})
}

func (r *edgeOneRepository) getSharing(match func(model.SharingDB) bool) (*model.SharingDB, error) {
	var result *model.SharingDB
	err := r.read(func(database *edgeOneDatabaseState) error {
		for i := range database.Sharings {
			if match(database.Sharings[i]) {
				value := database.Sharings[i]
				result = &value
				return nil
			}
		}
		return gorm.ErrRecordNotFound
	})
	return result, err
}

func (r *edgeOneRepository) getSharingByID(id string) (*model.SharingDB, error) {
	return r.getSharing(func(sharing model.SharingDB) bool { return sharing.ID == id })
}

func (r *edgeOneRepository) getSharings(creator *uint, pageIndex, pageSize int) ([]model.SharingDB, int64, error) {
	var result []model.SharingDB
	var count int64
	err := r.read(func(database *edgeOneDatabaseState) error {
		var sharings []model.SharingDB
		for i := range database.Sharings {
			if creator == nil || database.Sharings[i].CreatorId == *creator {
				sharings = append(sharings, database.Sharings[i])
			}
		}
		sort.Slice(sharings, func(i, j int) bool { return sharings[i].ID < sharings[j].ID })
		count = int64(len(sharings))
		result = pageEdgeOne(sharings, pageIndex, pageSize)
		return nil
	})
	return result, count, err
}

func (r *edgeOneRepository) createSharing(sharing *model.SharingDB) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.Sharings {
			if database.Sharings[i].ID == sharing.ID {
				return gorm.ErrDuplicatedKey
			}
		}
		database.Sharings = append(database.Sharings, *sharing)
		return nil
	})
}

func (r *edgeOneRepository) updateSharing(sharing *model.SharingDB) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.Sharings {
			if database.Sharings[i].ID == sharing.ID {
				database.Sharings[i] = *sharing
				return nil
			}
		}
		return gorm.ErrRecordNotFound
	})
}

func (r *edgeOneRepository) updateSharingID(oldID, newID string) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.Sharings {
			if database.Sharings[i].ID == newID {
				return gorm.ErrDuplicatedKey
			}
		}
		for i := range database.Sharings {
			if database.Sharings[i].ID == oldID {
				database.Sharings[i].ID = newID
				return nil
			}
		}
		return gorm.ErrRecordNotFound
	})
}

func (r *edgeOneRepository) deleteSharing(match func(model.SharingDB) bool) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		filtered := database.Sharings[:0]
		for i := range database.Sharings {
			if !match(database.Sharings[i]) {
				filtered = append(filtered, database.Sharings[i])
			}
		}
		database.Sharings = filtered
		return nil
	})
}

func (r *edgeOneRepository) getSSHKey(match func(model.SSHPublicKey) bool) (*model.SSHPublicKey, error) {
	var result *model.SSHPublicKey
	err := r.read(func(database *edgeOneDatabaseState) error {
		for i := range database.SSHKeys {
			if match(database.SSHKeys[i]) {
				value := database.SSHKeys[i]
				result = &value
				return nil
			}
		}
		return gorm.ErrRecordNotFound
	})
	return result, err
}

func (r *edgeOneRepository) getSSHKeyByID(id uint) (*model.SSHPublicKey, error) {
	return r.getSSHKey(func(key model.SSHPublicKey) bool { return key.ID == id })
}

func (r *edgeOneRepository) getSSHKeyByUserTitle(userID uint, title string) (*model.SSHPublicKey, error) {
	return r.getSSHKey(func(key model.SSHPublicKey) bool { return key.UserId == userID && key.Title == title })
}

func (r *edgeOneRepository) getSSHKeys(userID *uint, pageIndex, pageSize int) ([]model.SSHPublicKey, int64, error) {
	var result []model.SSHPublicKey
	var count int64
	err := r.read(func(database *edgeOneDatabaseState) error {
		var keys []model.SSHPublicKey
		for i := range database.SSHKeys {
			if userID == nil || database.SSHKeys[i].UserId == *userID {
				keys = append(keys, database.SSHKeys[i])
			}
		}
		sort.Slice(keys, func(i, j int) bool { return keys[i].ID < keys[j].ID })
		count = int64(len(keys))
		result = pageEdgeOne(keys, pageIndex, pageSize)
		return nil
	})
	return result, count, err
}

func (r *edgeOneRepository) createSSHKey(key *model.SSHPublicKey) error {
	original := *key
	var assigned uint
	err := r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.SSHKeys {
			if original.ID != 0 && database.SSHKeys[i].ID == original.ID {
				return gorm.ErrDuplicatedKey
			}
		}
		candidate := original
		candidate.ID = nextEdgeOneID(database, "ssh_keys", original.ID)
		assigned = candidate.ID
		database.SSHKeys = append(database.SSHKeys, candidate)
		return nil
	})
	if err == nil {
		key.ID = assigned
	}
	return err
}

func (r *edgeOneRepository) updateSSHKey(key *model.SSHPublicKey) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.SSHKeys {
			if database.SSHKeys[i].ID == key.ID {
				database.SSHKeys[i] = *key
				return nil
			}
		}
		return gorm.ErrRecordNotFound
	})
}

func (r *edgeOneRepository) deleteSSHKey(id uint) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.SSHKeys {
			if database.SSHKeys[i].ID == id {
				database.SSHKeys = append(database.SSHKeys[:i], database.SSHKeys[i+1:]...)
				break
			}
		}
		return nil
	})
}

func (r *edgeOneRepository) getTask(key string) (*model.TaskItem, error) {
	var result *model.TaskItem
	err := r.read(func(database *edgeOneDatabaseState) error {
		for i := range database.Tasks {
			if database.Tasks[i].Key == key {
				value := database.Tasks[i]
				result = &value
				return nil
			}
		}
		return gorm.ErrRecordNotFound
	})
	return result, err
}

func (r *edgeOneRepository) createTask(task *model.TaskItem) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.Tasks {
			if database.Tasks[i].Key == task.Key {
				return gorm.ErrDuplicatedKey
			}
		}
		database.Tasks = append(database.Tasks, *task)
		return nil
	})
}

func (r *edgeOneRepository) updateTask(task *model.TaskItem) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		for i := range database.Tasks {
			if database.Tasks[i].Key == task.Key {
				database.Tasks[i].PersistData = task.PersistData
				return nil
			}
		}
		return gorm.ErrRecordNotFound
	})
}

func edgeOneNodeInParent(node model.SearchNode, parent string) bool {
	if parent == "/" {
		return true
	}
	return node.Parent == parent || strings.HasPrefix(node.Parent, strings.TrimSuffix(parent, "/")+"/")
}

func (r *edgeOneRepository) createSearchNodes(nodes []model.SearchNode) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		database.SearchNodes = append(database.SearchNodes, nodes...)
		return nil
	})
}

func (r *edgeOneRepository) deleteSearchNodesByParent(path string) error {
	return r.update(func(database *edgeOneDatabaseState) error {
		path = strings.TrimSuffix(path, "/")
		lastSlash := strings.LastIndex(path, "/")
		parent, name := "/", strings.TrimPrefix(path, "/")
		if lastSlash >= 0 {
			parent = path[:lastSlash]
			if parent == "" {
				parent = "/"
			}
			name = path[lastSlash+1:]
		}
		filtered := database.SearchNodes[:0]
		for i := range database.SearchNodes {
			node := database.SearchNodes[i]
			if edgeOneNodeInParent(node, path) || (node.Parent == parent && node.Name == name) {
				continue
			}
			filtered = append(filtered, node)
		}
		database.SearchNodes = filtered
		return nil
	})
}

func (r *edgeOneRepository) clearSearchNodes() error {
	return r.update(func(database *edgeOneDatabaseState) error {
		database.SearchNodes = nil
		return nil
	})
}

func (r *edgeOneRepository) getSearchNodesByParent(parent string) ([]model.SearchNode, error) {
	var result []model.SearchNode
	err := r.read(func(database *edgeOneDatabaseState) error {
		for i := range database.SearchNodes {
			if database.SearchNodes[i].Parent == parent {
				result = append(result, database.SearchNodes[i])
			}
		}
		return nil
	})
	return result, err
}

func (r *edgeOneRepository) searchNodes(req model.SearchReq) ([]model.SearchNode, int64, error) {
	var result []model.SearchNode
	var count int64
	err := r.read(func(database *edgeOneDatabaseState) error {
		keywords := strings.Fields(strings.ToLower(req.Keywords))
		var matches []model.SearchNode
		for i := range database.SearchNodes {
			node := database.SearchNodes[i]
			if !edgeOneNodeInParent(node, req.Parent) {
				continue
			}
			if req.Scope == 1 && !node.IsDir {
				continue
			}
			if req.Scope == 2 && node.IsDir {
				continue
			}
			name := strings.ToLower(node.Name)
			matched := true
			for _, keyword := range keywords {
				if !strings.Contains(name, keyword) {
					matched = false
					break
				}
			}
			if matched {
				matches = append(matches, node)
			}
		}
		sort.SliceStable(matches, func(i, j int) bool { return matches[i].Name < matches[j].Name })
		count = int64(len(matches))
		result = pageEdgeOne(matches, req.Page, req.PerPage)
		return nil
	})
	return result, count, err
}

func edgeOneErrorIsNotFound(err error) bool {
	return errors.Is(err, gorm.ErrRecordNotFound)
}
