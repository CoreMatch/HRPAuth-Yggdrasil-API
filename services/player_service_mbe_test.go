package services

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/lnb/HRPAuth-Yggdrasil-API/config"
	"github.com/lnb/HRPAuth-Yggdrasil-API/database"
	"github.com/lnb/HRPAuth-Yggdrasil-API/models"
	"github.com/lnb/HRPAuth-Yggdrasil-API/utils"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// setupPlayerTestDB mirrors setupAdminTestDB but adds the tokens table so
// ResolveAccount can validate a local Yggdrasil token without touching the
// core.
func setupPlayerTestDB(t *testing.T) {
	t.Helper()
	resetMBEPendingForTest()
	// Bind paths now schedule skin syncs; keep them out of unrelated tests.
	t.Cleanup(OverrideSkinSyncDispatchForTest(func(string, string, func()) {}))
	if config.AppConfig == nil {
		config.AppConfig = &config.Config{}
	}
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "player-test.db")), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	for _, stmt := range []string{
		`CREATE TABLE accounts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			core_user_id varchar(32) UNIQUE,
			password varchar(255),
			cbh BOOLEAN NOT NULL DEFAULT 1,
			register_at datetime,
			last_sign_at datetime,
			created_at datetime,
			updated_at datetime
		)`,
		`CREATE TABLE profiles (
			id varchar(32) PRIMARY KEY,
			account_id INTEGER,
			name varchar(30) UNIQUE,
			model varchar(16) DEFAULT 'default',
			mojang_uuid varchar(32) UNIQUE,
			mbe BOOLEAN NOT NULL DEFAULT 0,
			skin_sync BOOLEAN NOT NULL DEFAULT 1,
			skin_sync_mark varchar(128),
			is_default varchar(8) NOT NULL DEFAULT 'no',
			created_at datetime,
			updated_at datetime,
			deleted_at datetime
		)`,
		`CREATE TABLE tokens (desktop_family TEXT,
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			access_token varchar(255) UNIQUE,
			client_token varchar(255),
			account_id INTEGER,
			selected_profile_id varchar(32),
			issued_at bigint,
			expires_in_days INTEGER DEFAULT 15,
			state varchar(20) DEFAULT 'valid',
			created_at datetime
		)`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("create tables: %v", err)
		}
	}
	database.DB = db
}

// seedPlayerAccountWithToken seeds an account with one default profile (optionally
// carrying a mojang_uuid) and a valid local token, returning the bearer string.
func seedPlayerAccountWithToken(t *testing.T, name string, mojangUUID string) (int, string) {
	t.Helper()
	var uuidPtr *string
	if mojangUUID != "" {
		uuidPtr = &mojangUUID
	}
	account := models.Account{CBH: true}
	if err := database.DB.Create(&account).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	profile := models.Profile{
		ID:         "p" + name,
		AccountID:  account.ID,
		Name:       name,
		Model:      "default",
		MojangUUID: uuidPtr,
		SkinSync:   true,
		IsDefault:  "yes",
	}
	if err := database.DB.Create(&profile).Error; err != nil {
		t.Fatalf("seed profile: %v", err)
	}
	bearer := "tok-" + name
	token := models.Token{
		AccessToken:   bearer,
		AccountID:     account.ID,
		IssuedAt:      utils.CurrentTimestampMillis(),
		ExpiresInDays: 15,
		State:         "valid",
	}
	if err := database.DB.Create(&token).Error; err != nil {
		t.Fatalf("seed token: %v", err)
	}
	return account.ID, bearer
}

// seedExtraProfile adds a non-default profile to an existing account.
func seedExtraProfile(t *testing.T, accountID int, profileID, name string) *models.Profile {
	t.Helper()
	profile := models.Profile{
		ID:        profileID,
		AccountID: accountID,
		Name:      name,
		Model:     "default",
		SkinSync:  true,
		IsDefault: "no",
	}
	if err := database.DB.Create(&profile).Error; err != nil {
		t.Fatalf("seed extra profile: %v", err)
	}
	return &profile
}

// TestEnableMojangBindOpensWindow covers the enable branch of the mbe state
// machine at profile level: mbe flips to true and a 15-minute revert is
// scheduled for the default profile.
func TestEnableMojangBindOpensWindow(t *testing.T) {
	setupPlayerTestDB(t)
	ps := NewPlayerService()
	_, bearer := seedPlayerAccountWithToken(t, "alex", "")

	info, err := ps.EnableMojangBind(bearer, "")
	if err != nil {
		t.Fatalf("enable: %v", err)
	}
	if !info.MBE {
		t.Fatal("player info must report mbe=true after enable")
	}
	if info.ProfileID != "palex" {
		t.Fatalf("summary must be sourced from the default profile, got %q", info.ProfileID)
	}

	var reloaded models.Profile
	if err := database.DB.First(&reloaded, "id = ?", "palex").Error; err != nil {
		t.Fatalf("reload profile: %v", err)
	}
	if !reloaded.MBE {
		t.Fatal("profile mbe must be true in the database after enable")
	}
	if MBETimeoutFor("palex").IsZero() {
		t.Fatal("a pending revert must be scheduled for the profile after enable")
	}
}

// TestEnableMojangBindTargetsRequestedProfile: passing an explicit profile_id
// opens the window on that profile instead of the default one.
func TestEnableMojangBindTargetsRequestedProfile(t *testing.T) {
	setupPlayerTestDB(t)
	ps := NewPlayerService()
	accountID, bearer := seedPlayerAccountWithToken(t, "alex", "")
	extra := seedExtraProfile(t, accountID, "psecondary", "secondary")

	info, err := ps.EnableMojangBind(bearer, extra.ID)
	if err != nil {
		t.Fatalf("enable on secondary: %v", err)
	}
	if info.ProfileID != extra.ID || !info.MBE {
		t.Fatalf("summary must reflect the requested profile: %+v", info)
	}

	var def models.Profile
	database.DB.First(&def, "id = ?", "palex")
	if def.MBE {
		t.Fatal("default profile must stay untouched when another profile is requested")
	}
	var sec models.Profile
	database.DB.First(&sec, "id = ?", extra.ID)
	if !sec.MBE {
		t.Fatal("requested profile must carry mbe=true")
	}
	if MBETimeoutFor(extra.ID).IsZero() || !MBETimeoutFor("palex").IsZero() {
		t.Fatal("revert must be scheduled only for the requested profile")
	}

	// Unknown / foreign profile ids are rejected.
	if _, err := ps.EnableMojangBind(bearer, "pdoesnotexist"); !errors.Is(err, ErrActionProfileNotFound) {
		t.Fatalf("err = %v, want ErrActionProfileNotFound", err)
	}
}

// TestEnableMojangBindNoOpWhenAlreadyBound: a profile that already carries a
// mojang_uuid cannot re-open the bind window; nothing is written.
func TestEnableMojangBindNoOpWhenAlreadyBound(t *testing.T) {
	setupPlayerTestDB(t)
	ps := NewPlayerService()
	_, bearer := seedPlayerAccountWithToken(t, "alex", "f7c77d999f154a66a87dc4a51ef30d19")

	info, err := ps.EnableMojangBind(bearer, "")
	if err != nil {
		t.Fatalf("enable: %v", err)
	}
	if info.MBE {
		t.Fatal("already-bound profile must not report mbe=true")
	}
	if info.MojangUUID != "f7c77d999f154a66a87dc4a51ef30d19" {
		t.Fatalf("summary must surface the profile mojang_uuid, got %q", info.MojangUUID)
	}

	var reloaded models.Profile
	database.DB.First(&reloaded, "id = ?", "palex")
	if reloaded.MBE {
		t.Fatal("already-bound profile must keep mbe=false")
	}
	if !MBETimeoutFor("palex").IsZero() {
		t.Fatal("no revert may be scheduled for an already-bound profile")
	}
}

// TestDisableMojangBindCancelsWindow covers the disable branch: mbe resets to
// false and the pending revert is cancelled.
func TestDisableMojangBindCancelsWindow(t *testing.T) {
	setupPlayerTestDB(t)
	ps := NewPlayerService()
	_, bearer := seedPlayerAccountWithToken(t, "alex", "")

	if _, err := ps.EnableMojangBind(bearer, ""); err != nil {
		t.Fatalf("enable: %v", err)
	}
	info, err := ps.DisableMojangBind(bearer, "")
	if err != nil {
		t.Fatalf("disable: %v", err)
	}
	if info.MBE {
		t.Fatal("player info must report mbe=false after disable")
	}

	var reloaded models.Profile
	database.DB.First(&reloaded, "id = ?", "palex")
	if reloaded.MBE {
		t.Fatal("profile mbe must be false in the database after disable")
	}
	if !MBETimeoutFor("palex").IsZero() {
		t.Fatal("disable must cancel the pending revert")
	}
}

// TestSetDefaultProfileSwapsSelection verifies the is_default column: exactly
// one profile keeps "yes" and the summary follows the new selection.
func TestSetDefaultProfileSwapsSelection(t *testing.T) {
	setupPlayerTestDB(t)
	ps := NewPlayerService()
	accountID, bearer := seedPlayerAccountWithToken(t, "alex", "")
	bound := "f7c77d999f154a66a87dc4a51ef30d19"
	extra := seedExtraProfile(t, accountID, "psecondary", "secondary")
	if err := database.DB.Model(&models.Profile{}).Where("id = ?", extra.ID).
		Update("mojang_uuid", bound).Error; err != nil {
		t.Fatalf("bind secondary: %v", err)
	}

	info, err := ps.SetDefaultProfile(bearer, extra.ID)
	if err != nil {
		t.Fatalf("set default: %v", err)
	}
	if info.ProfileID != extra.ID || info.MojangUUID != bound {
		t.Fatalf("summary must follow the new default profile: %+v", info)
	}

	var def models.Profile
	database.DB.First(&def, "id = ?", "palex")
	if def.IsDefault != "no" {
		t.Fatalf("previous default must be marked no, got %q", def.IsDefault)
	}
	var sec models.Profile
	database.DB.First(&sec, "id = ?", extra.ID)
	if sec.IsDefault != "yes" {
		t.Fatalf("selected profile must be marked yes, got %q", sec.IsDefault)
	}

	// ResolveAccount-level: profile-less bearer and empty id are rejected.
	if _, err := ps.SetDefaultProfile(bearer, ""); !errors.Is(err, ErrActionProfileNotFound) {
		t.Fatalf("err = %v, want ErrActionProfileNotFound for empty profile_id", err)
	}
	if _, err := ps.SetDefaultProfile(bearer, "pnope"); !errors.Is(err, ErrActionProfileNotFound) {
		t.Fatalf("err = %v, want ErrActionProfileNotFound for foreign profile_id", err)
	}
}

// fakeCoreUserServer answers /internal/verify-token with a fixed user.
func fakeCoreUserServer(t *testing.T, uuid, username string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/verify-token" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true,
			"data": map[string]interface{}{
				"uuid":     uuid,
				"username": username,
			},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestCreateProfileFirstProfileBecomesDefaultAndCapIsEnforced covers the
// Model B profile cap: the first profile is auto-selected as default and
// yggdrasil.limits.max_profiles_per_account bounds the total.
func TestCreateProfileFirstProfileBecomesDefaultAndCapIsEnforced(t *testing.T) {
	setupPlayerTestDB(t)
	oldLimits := config.AppConfig.Yggdrasil.Limits.MaxProfilesPerAccount
	config.AppConfig.Yggdrasil.Limits.MaxProfilesPerAccount = 2
	t.Cleanup(func() {
		config.AppConfig.Yggdrasil.Limits.MaxProfilesPerAccount = oldLimits
	})

	srv := fakeCoreUserServer(t, "core-cap-user", "capname")
	ps := NewPlayerService()
	ps.coreClient.BaseURL = srv.URL
	ps.coreClient.HTTPClient = srv.Client()

	first, err := ps.CreateProfile("core-token", "11111111111111111111111111111111", "")
	if err != nil {
		t.Fatalf("create first profile: %v", err)
	}
	var firstProfile models.Profile
	if err := database.DB.First(&firstProfile, first.ID).Error; err != nil {
		t.Fatalf("reload first profile: %v", err)
	}
	if firstProfile.IsDefault != "yes" {
		t.Fatalf("the account's first profile must be the default, got %q", firstProfile.IsDefault)
	}

	if _, err := ps.CreateProfile("core-token", "22222222222222222222222222222222", "captwo"); err != nil {
		t.Fatalf("create second profile: %v", err)
	}
	var second models.Profile
	database.DB.First(&second, "id = ?", "22222222222222222222222222222222")
	if second.IsDefault != "no" {
		t.Fatalf("non-first profiles must be marked no, got %q", second.IsDefault)
	}

	_, err = ps.CreateProfile("core-token", "33333333333333333333333333333333", "capthree")
	if !errors.Is(err, ErrProfileLimitExceeded) {
		t.Fatalf("err = %v, want ErrProfileLimitExceeded", err)
	}

	// Negative limits disable the cap entirely.
	config.AppConfig.Yggdrasil.Limits.MaxProfilesPerAccount = -1
	if _, err := ps.CreateProfile("core-token", "33333333333333333333333333333333", "capthree"); err != nil {
		t.Fatalf("unlimited mode must allow a third profile: %v", err)
	}
}

// TestGetPlayerInfoForProfileSelection checks the summary sources: the plain
// getter follows the default profile, GetPlayerInfoFor honours an explicit
// selection.
func TestGetPlayerInfoForProfileSelection(t *testing.T) {
	setupPlayerTestDB(t)
	ps := NewPlayerService()
	accountID, bearer := seedPlayerAccountWithToken(t, "alex", "")
	bound := "f7c77d999f154a66a87dc4a51ef30d19"
	extra := seedExtraProfile(t, accountID, "psecondary", "secondary")
	if err := database.DB.Model(&models.Profile{}).Where("id = ?", extra.ID).
		Update("mojang_uuid", bound).Error; err != nil {
		t.Fatalf("bind secondary: %v", err)
	}

	info, err := ps.GetPlayerInfo(bearer)
	if err != nil {
		t.Fatalf("player info: %v", err)
	}
	if info.ProfileID != "palex" || info.MojangUUID != "" {
		t.Fatalf("default summary must use the default profile: %+v", info)
	}

	info, err = ps.GetPlayerInfoFor(bearer, extra.ID)
	if err != nil {
		t.Fatalf("player info for secondary: %v", err)
	}
	if info.ProfileID != extra.ID || info.MojangUUID != bound {
		t.Fatalf("explicit summary must use the requested profile: %+v", info)
	}

	if _, err := ps.GetPlayerInfoFor(bearer, "pnope"); !errors.Is(err, ErrActionProfileNotFound) {
		t.Fatalf("err = %v, want ErrActionProfileNotFound", err)
	}
}

// TestResolveAccountRejectsUnknownBearer guards the auth error path.
func TestResolveAccountRejectsUnknownBearer(t *testing.T) {
	setupPlayerTestDB(t)
	ps := NewPlayerService()

	_, err := ps.ResolveAccount("no-such-token")
	if !errors.Is(err, ErrAccountNotBound) {
		t.Fatalf("err = %v, want ErrAccountNotBound", err)
	}
	_, err = ps.ResolveAccount("")
	if !errors.Is(err, ErrAccountNotBound) {
		t.Fatalf("err = %v, want ErrAccountNotBound for empty bearer", err)
	}
}

// TestResolveAccountRejectsExpiredToken guards the token-expiry branch of
// ValidateToken used by the mbe endpoints.
func TestResolveAccountRejectsExpiredToken(t *testing.T) {
	setupPlayerTestDB(t)
	ps := NewPlayerService()
	accountID, bearer := seedPlayerAccountWithToken(t, "alex", "")

	// Force the token into the past (issued 30 days ago, valid 15 days).
	if err := database.DB.Model(&models.Token{}).Where("account_id = ?", accountID).
		Update("issued_at", time.Now().Add(-30*24*time.Hour).UnixMilli()).Error; err != nil {
		t.Fatalf("age token: %v", err)
	}

	_, err := ps.ResolveAccount(bearer)
	if !errors.Is(err, ErrAccountNotBound) {
		t.Fatalf("err = %v, want ErrAccountNotBound for expired token", err)
	}
}

func TestProfileOwnerSeparatesMinecraftFromCore(t *testing.T) {
	setupPlayerTestDB(t)
	const core = "00112233445566778899aabbccddeeff"
	const profile = "11112233445566778899aabbccddeeff"
	svc := new(PlayerService)
	exec := func(q string, args ...any) {
		if err := database.DB.Exec(q, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	check := func(id, expected string) {
		owner, err := svc.ProfileOwner(id)
		if err != nil || expected == "" && owner != nil || expected != "" && (owner == nil || *owner != expected) {
			t.Fatalf("unexpected mapping %v", err)
		}
	}
	exec("INSERT INTO accounts(id,cbh) VALUES(1,0)")
	exec("INSERT INTO profiles(id,account_id) VALUES(?,1)", profile)
	check(profile, "")
	exec("UPDATE accounts SET core_user_id=?", core)
	check(profile, "")
	exec("UPDATE accounts SET cbh=1")
	check(profile, core)
	check(core, "")
	exec("UPDATE profiles SET deleted_at=CURRENT_TIMESTAMP")
	check(profile, "")
}
