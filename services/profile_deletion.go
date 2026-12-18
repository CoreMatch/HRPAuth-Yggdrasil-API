package services

import (
	"errors"
	"log"
	"strings"
	"time"

	"github.com/lnb/HRPAuth-Yggdrasil-API/database"
	"github.com/lnb/HRPAuth-Yggdrasil-API/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const profileDeletionGrace = 3 * 24 * time.Hour

var ErrProfileDeletionExpired = errors.New("profile deletion recovery period expired")

type ManagedProfile struct {
	GameProfile
	IsDefault   bool       `json:"is_default"`
	DeleteAfter *time.Time `json:"delete_after"`
}

func managedProfile(profile models.Profile) ManagedProfile {
	result := ManagedProfile{
		GameProfile: GameProfile{ID: profile.ID, Name: profile.Name, Model: profile.Model},
		IsDefault:   profile.IsDefault == "yes",
	}
	if profile.DeletedAt.Valid {
		deadline := profile.DeletedAt.Time.UTC().Add(profileDeletionGrace)
		result.DeleteAfter = &deadline
	}
	return result
}

func (ps *PlayerService) ListProfiles(bearer string) ([]ManagedProfile, error) {
	var user *models.User
	var err error
	if strings.HasPrefix(bearer, "sc1_") {
		user, _, err = ps.coreClient.DesktopUser(bearer, "minecraft.profiles")
	} else {
		user, err = ps.coreClient.VerifyToken(strings.TrimSpace(bearer))
	}
	if err != nil || user == nil || user.UUID == "" {
		return nil, ErrCoreTokenInvalid
	}

	var profiles []models.Profile
	accountID := database.DB.Model(&models.Account{}).Select("id").Where("core_user_id = ?", user.UUID)
	if err := database.DB.Unscoped().Where("account_id = (?)", accountID).
		Order("deleted_at ASC, CASE WHEN is_default = 'yes' THEN 0 ELSE 1 END, id ASC").Find(&profiles).Error; err != nil {
		return nil, err
	}
	result := make([]ManagedProfile, 0, len(profiles))
	for _, profile := range profiles {
		result = append(result, managedProfile(profile))
	}
	return result, nil
}

func (ps *PlayerService) SetProfileDeletion(bearer, profileID string, deleting bool) (*ManagedProfile, error) {
	user, err := ps.coreClient.VerifyToken(strings.TrimSpace(bearer))
	if err != nil || user == nil || user.UUID == "" {
		return nil, ErrCoreTokenInvalid
	}

	profileID = normalizeProfileUUID(profileID)
	if profileID == "" {
		return nil, ErrActionProfileNotFound
	}

	if deleting {
		unlock, err := acquireTextureStorageLock()
		if err != nil {
			return nil, err
		}
		defer unlock()
	}

	var profile models.Profile
	err = database.DB.Transaction(func(tx *gorm.DB) error {
		var account models.Account
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("core_user_id = ?", user.UUID).First(&account).Error; err != nil {
			return profileLookupError(err)
		}
		if err := tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND account_id = ?", profileID, account.ID).First(&profile).Error; err != nil {
			return profileLookupError(err)
		}

		if profile.DeletedAt.Valid == deleting {
			return nil
		}
		now := time.Now().UTC().Truncate(time.Millisecond)
		if deleting {
			if err := tx.Model(&profile).Updates(map[string]any{
				"deleted_at": now, "is_default": "no", "mbe": false,
			}).Error; err != nil {
				return err
			}
			profile.DeletedAt = gorm.DeletedAt{Time: now, Valid: true}
			profile.IsDefault = "no"
			if err := deleteProfileAccess(tx, profile.ID); err != nil {
				return err
			}
		} else {
			if !now.Before(profile.DeletedAt.Time.Add(profileDeletionGrace)) {
				return ErrProfileDeletionExpired
			}
			if err := tx.Unscoped().Model(&profile).Update("deleted_at", nil).Error; err != nil {
				return err
			}
			profile.DeletedAt = gorm.DeletedAt{}
		}

		var active models.Profile
		if err := tx.Where("account_id = ?", account.ID).Order("CASE WHEN is_default = 'yes' THEN 0 ELSE 1 END, id ASC").First(&active).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if active.IsDefault != "yes" {
			if err := tx.Model(&active).Update("is_default", "yes").Error; err != nil {
				return err
			}
		}
		if active.ID == profile.ID {
			profile.IsDefault = "yes"
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	result := managedProfile(profile)
	return &result, nil
}

func profileLookupError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrActionProfileNotFound
	}
	return err
}

func lockProfileAccount(tx *gorm.DB, accountID int) error {
	var account models.Account
	return profileLookupError(tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&account, accountID).Error)
}

func deleteProfileAccess(tx *gorm.DB, profileID string) error {
	if err := tx.Where("selected_profile_id = ?", profileID).Delete(&models.Token{}).Error; err != nil {
		return err
	}
	return tx.Where("profile_id = ?", profileID).Delete(&models.Session{}).Error
}

func PurgeDeletedProfiles() {
	unlock, err := acquireTextureStorageLock()
	if err != nil {
		log.Printf("[ProfileCleanup] failed to lock texture storage: %v", err)
		return
	}
	defer unlock()

	cutoff := time.Now().UTC().Add(-profileDeletionGrace)
	var profiles []models.Profile
	if err := database.DB.Unscoped().Select("id", "account_id").
		Where("deleted_at <= ? AND account_id IS NOT NULL", cutoff).Find(&profiles).Error; err != nil {
		log.Printf("[ProfileCleanup] failed to query expired profiles: %v", err)
		return
	}
	for _, candidate := range profiles {
		if err := purgeDeletedProfile(candidate, cutoff); err != nil {
			log.Printf("[ProfileCleanup] failed to purge profile %s: %v", candidate.ID, err)
		}
	}
}

func purgeDeletedProfile(candidate models.Profile, cutoff time.Time) error {
	return database.DB.Transaction(func(tx *gorm.DB) error {
		if err := lockProfileAccount(tx, candidate.AccountID); err != nil {
			if errors.Is(err, ErrActionProfileNotFound) {
				return nil
			}
			return err
		}
		var profile models.Profile
		if err := tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND account_id = ? AND deleted_at <= ?", candidate.ID, candidate.AccountID, cutoff).
			First(&profile).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if err := deleteProfileAccess(tx, profile.ID); err != nil {
			return err
		}
		if err := tx.Where("profile_id = ?", profile.ID).Delete(&models.ProfileKey{}).Error; err != nil {
			return err
		}
		if err := tx.Where("profile_id = ? AND name <> ?", profile.ID, "textures").Delete(&models.ProfileProperty{}).Error; err != nil {
			return err
		}

		// Keep texture rows as retryable work for the reference-aware storage cleanup.
		if err := tx.Model(&models.ProfileProperty{}).Where("profile_id = ? AND name = ?", profile.ID, "textures").
			Update("delete_when", time.Now().Unix()).Error; err != nil {
			return err
		}
		return tx.Unscoped().Model(&profile).UpdateColumns(map[string]any{
			"account_id": nil, "name": nil, "model": nil, "mojang_uuid": nil,
			"mbe": false, "skin_sync": false, "skin_sync_mark": nil, "is_default": "no",
			"created_at": nil, "updated_at": nil,
		}).Error
	})
}
