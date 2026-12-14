package services

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lnb/HRPAuth-Yggdrasil-API/config"
	"github.com/lnb/HRPAuth-Yggdrasil-API/database"
	"github.com/lnb/HRPAuth-Yggdrasil-API/models"
	"gorm.io/gorm"
)

func TestProfileDeletionLifecycle(t *testing.T) {
	setupPlayerTestDB(t)
	oldConfig := config.AppConfig
	testConfig := *oldConfig
	testConfig.Yggdrasil.Limits.MaxProfilesPerAccount = 3
	config.AppConfig = &testConfig
	t.Cleanup(func() { config.AppConfig = oldConfig })
	oldLock := acquireTextureStorageLock
	acquireTextureStorageLock = func() (func(), error) { return func() {}, nil }
	t.Cleanup(func() { acquireTextureStorageLock = oldLock })

	if err := database.DB.AutoMigrate(&models.Session{}, &models.ProfileKey{}, &models.ProfileProperty{}); err != nil {
		t.Fatal(err)
	}
	if err := database.DB.Exec("CREATE TABLE library_texture_list_cape (hash varchar(64))").Error; err != nil {
		t.Fatal(err)
	}
	core := fakeCoreUserServer(t, "core-delete", "First")
	ps := NewPlayerService()
	ps.coreClient.BaseURL = core.URL
	ps.coreClient.HTTPClient = core.Client()
	const bearer = "core-token"

	if profiles, err := ps.ListProfiles(bearer); err != nil || profiles == nil || len(profiles) != 0 {
		t.Fatalf("empty profile list = %+v, %v", profiles, err)
	}
	profile, err := ps.CreateProfile(bearer, strings.Repeat("1", 32), "First")
	if err != nil {
		t.Fatal(err)
	}
	second, err := ps.CreateProfile(bearer, strings.Repeat("2", 32), "Second")
	if err != nil {
		t.Fatal(err)
	}
	var original models.Profile
	if err := database.DB.First(&original, "id = ?", profile.ID).Error; err != nil {
		t.Fatal(err)
	}

	ts := NewTextureService()
	config.AppConfig.Yggdrasil.Server.TexturesStorage = t.TempDir()
	exclusiveHash := strings.Repeat("a", 64)
	profileSharedHash := strings.Repeat("b", 64)
	librarySharedHash := strings.Repeat("c", 64)
	for _, hash := range []string{exclusiveHash, profileSharedHash, librarySharedHash} {
		if err := ts.SaveTexture([]byte("test PNG"), hash); err != nil {
			t.Fatal(err)
		}
		for _, file := range []string{hash + "_skin.webp", hash + "_cape.webp", avatarFileName(hash)} {
			if err := ts.SavePreview([]byte("test preview"), file); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := database.DB.Exec("INSERT INTO library_texture_list_cape (hash) VALUES (?)", librarySharedHash).Error; err != nil {
		t.Fatal(err)
	}
	const textureBase = "https://ygg.example/textures/"
	for _, asset := range []models.ProfileProperty{
		textureProperty(t, profile.ID, 0, map[string]models.TextureInfo{
			"SKIN": {URL: textureBase + exclusiveHash},
			"CAPE": {URL: textureBase + profileSharedHash},
		}),
		textureProperty(t, profile.ID, time.Now().Add(24*time.Hour).Unix(), map[string]models.TextureInfo{
			"CAPE": {URL: textureBase + librarySharedHash},
		}),
		textureProperty(t, second.ID, 0, map[string]models.TextureInfo{
			"CAPE": {URL: textureBase + profileSharedHash},
		}),
	} {
		if err := database.DB.Create(&asset).Error; err != nil {
			t.Fatal(err)
		}
	}

	foreignCore := fakeCoreUserServer(t, "different-owner", "Other")
	foreign := NewPlayerService()
	foreign.coreClient.BaseURL = foreignCore.URL
	foreign.coreClient.HTTPClient = foreignCore.Client()
	if _, err := foreign.SetProfileDeletion(bearer, profile.ID, true); !errors.Is(err, ErrActionProfileNotFound) {
		t.Fatalf("deleting another owner's profile: %v", err)
	}

	auth := ps.authSvc
	if !auth.CreateToken("old-token", "client", original.AccountID, profile.ID, 1) ||
		!auth.CreateSession(profile.ID, "server", "127.0.0.1") {
		t.Fatal("setup token or session failed")
	}
	pending, err := ps.SetProfileDeletion(bearer, profile.ID, true)
	if err != nil || pending.DeleteAfter == nil || pending.IsDefault {
		t.Fatalf("schedule deletion = %+v, %v", pending, err)
	}
	repeat, err := ps.SetProfileDeletion(bearer, profile.ID, true)
	if err != nil || !repeat.DeleteAfter.Equal(*pending.DeleteAfter) {
		t.Fatalf("repeat deletion = %+v, %v", repeat, err)
	}
	if auth.IsProfileOwnedByAccount(profile.ID, original.AccountID) ||
		auth.ValidateTokenForRefresh("old-token", "client") != nil ||
		auth.GetSessionByProfileAndServer("First", "server") != nil ||
		auth.CreateSession(profile.ID, "server", "127.0.0.1") ||
		auth.CreateToken("race-token", "client", original.AccountID, profile.ID, 1) {
		t.Fatal("pending profile remains usable")
	}
	if active := auth.GetDefaultProfile(original.AccountID); active == nil || active.ID != second.ID {
		t.Fatalf("replacement default = %+v", active)
	}
	PurgeDeletedProfiles()
	if _, err := ts.GetTexturePath(exclusiveHash); err != nil {
		t.Fatal("texture removed during grace window")
	}
	restored, err := ps.SetProfileDeletion(bearer, profile.ID, false)
	if err != nil || restored.DeleteAfter != nil || restored.IsDefault {
		t.Fatalf("restore = %+v, %v", restored, err)
	}
	if !auth.IsProfileOwnedByAccount(profile.ID, original.AccountID) ||
		auth.GetSessionByProfileAndServer("First", "server") != nil {
		t.Fatal("restore did not recover the profile or revived its old session")
	}

	if _, err := ps.SetProfileDeletion(bearer, profile.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := database.DB.Unscoped().Model(&original).
		Update("deleted_at", time.Now().UTC().Add(-profileDeletionGrace-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := ps.SetProfileDeletion(bearer, profile.ID, false); !errors.Is(err, ErrProfileDeletionExpired) {
		t.Fatalf("late restore: %v", err)
	}
	PurgeDeletedProfiles()
	if count := ts.CleanupOrphanedTextures(); count != 2 {
		t.Fatalf("cleaned %d texture rows; want 2", count)
	}
	profiles, err := ps.ListProfiles(bearer)
	if err != nil || len(profiles) != 1 || profiles[0].ID != second.ID {
		t.Fatalf("profiles after purge = %+v, %v", profiles, err)
	}
	if _, err := foreign.CreateProfile(bearer, profile.ID, "AnyName"); !errors.Is(err, ErrProfileUUIDConflict) {
		t.Fatalf("reclaiming retired UUID: %v", err)
	}
	if _, err := ps.CreateProfile(bearer, strings.Repeat("3", 32), "First"); err != nil {
		t.Fatalf("profile name should be reusable: %v", err)
	}
	if err := database.DB.First(&models.Profile{}, "id = ?", profile.ID).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("purged profile is visible: %v", err)
	}
	if _, err := ts.GetTexturePath(exclusiveHash); err == nil {
		t.Fatal("unshared texture was not removed")
	}
	for _, file := range []string{exclusiveHash + "_skin.webp", exclusiveHash + "_cape.webp", avatarFileName(exclusiveHash)} {
		if _, err := os.Stat(filepath.Join(config.AppConfig.Yggdrasil.Server.TexturesStorage, previewsSubDir, file)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unshared preview %s: want missing file, got %v", file, err)
		}
	}
	for _, hash := range []string{profileSharedHash, librarySharedHash} {
		if _, err := ts.GetTexturePath(hash); err != nil {
			t.Fatalf("shared texture %s was removed: %v", hash, err)
		}
	}
}
