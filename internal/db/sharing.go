package db

import (
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils/random"
	"github.com/pkg/errors"
)

func GetSharingById(id string) (*model.SharingDB, error) {
	if edgeOne != nil {
		return edgeOne.getSharingByID(id)
	}
	s := model.SharingDB{ID: id}
	if err := db.Where(s).First(&s).Error; err != nil {
		return nil, errors.Wrapf(err, "failed get sharing")
	}
	return &s, nil
}

func GetSharings(pageIndex, pageSize int) (sharings []model.SharingDB, count int64, err error) {
	if edgeOne != nil {
		return edgeOne.getSharings(nil, pageIndex, pageSize)
	}
	sharingDB := db.Model(&model.SharingDB{})
	if err := sharingDB.Count(&count).Error; err != nil {
		return nil, 0, errors.Wrapf(err, "failed get sharings count")
	}
	if err := sharingDB.Order(columnName("id")).Offset((pageIndex - 1) * pageSize).Limit(pageSize).Find(&sharings).Error; err != nil {
		return nil, 0, errors.Wrapf(err, "failed get find sharings")
	}
	return sharings, count, nil
}

func GetSharingsByCreatorId(creator uint, pageIndex, pageSize int) (sharings []model.SharingDB, count int64, err error) {
	if edgeOne != nil {
		return edgeOne.getSharings(&creator, pageIndex, pageSize)
	}
	sharingDB := db.Model(&model.SharingDB{})
	cond := model.SharingDB{CreatorId: creator}
	if err := sharingDB.Where(cond).Count(&count).Error; err != nil {
		return nil, 0, errors.Wrapf(err, "failed get sharings count")
	}
	if err := sharingDB.Where(cond).Order(columnName("id")).Offset((pageIndex - 1) * pageSize).Limit(pageSize).Find(&sharings).Error; err != nil {
		return nil, 0, errors.Wrapf(err, "failed get find sharings")
	}
	return sharings, count, nil
}

func CreateSharing(s *model.SharingDB) (string, error) {
	if edgeOne != nil {
		if s.ID == "" {
			id := random.String(8)
			for len(id) < 12 {
				_, findErr := edgeOne.getSharingByID(id)
				if edgeOneErrorIsNotFound(findErr) {
					s.ID = id
					return id, edgeOne.createSharing(s)
				}
				if findErr != nil {
					return "", findErr
				}
				id += random.String(1)
			}
			return "", errors.New("failed find valid id")
		}
		if _, findErr := edgeOne.getSharingByID(s.ID); findErr == nil {
			return "", errors.New("sharing already exist")
		} else if !edgeOneErrorIsNotFound(findErr) {
			return "", findErr
		}
		return s.ID, edgeOne.createSharing(s)
	}
	if s.ID == "" {
		id := random.String(8)
		for len(id) < 12 {
			old := model.SharingDB{
				ID: id,
			}
			if err := db.Where(old).First(&old).Error; err != nil {
				s.ID = id
				return id, errors.WithStack(db.Create(s).Error)
			}
			id += random.String(1)
		}
		return "", errors.New("failed find valid id")
	} else {
		query := model.SharingDB{ID: s.ID}
		if err := db.Where(query).First(&query).Error; err == nil {
			return "", errors.New("sharing already exist")
		}
		return s.ID, errors.WithStack(db.Create(s).Error)
	}
}

func UpdateSharing(s *model.SharingDB) error {
	if edgeOne != nil {
		return edgeOne.updateSharing(s)
	}
	return errors.WithStack(db.Save(s).Error)
}

func UpdateSharingId(oldId, newId string) error {
	if edgeOne != nil {
		if _, err := edgeOne.getSharingByID(newId); err == nil {
			return errors.New("sharing id already exists")
		}
		return edgeOne.updateSharingID(oldId, newId)
	}
	// Check if new ID already exists
	if err := db.Where("id = ?", newId).First(&model.SharingDB{}).Error; err == nil {
		return errors.New("sharing id already exists")
	}
	return errors.WithStack(db.Model(&model.SharingDB{}).Where("id = ?", oldId).Update("id", newId).Error)
}

func DeleteSharingById(id string) error {
	if edgeOne != nil {
		return edgeOne.deleteSharing(func(sharing model.SharingDB) bool { return sharing.ID == id })
	}
	s := model.SharingDB{ID: id}
	return errors.WithStack(db.Where(s).Delete(&s).Error)
}

func DeleteSharingsByCreatorId(creatorId uint) error {
	if edgeOne != nil {
		return edgeOne.deleteSharing(func(sharing model.SharingDB) bool { return sharing.CreatorId == creatorId })
	}
	return errors.WithStack(db.Where("creator_id = ?", creatorId).Delete(&model.SharingDB{}).Error)
}
