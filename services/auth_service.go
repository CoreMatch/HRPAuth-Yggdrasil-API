package services

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/lnb/HRPAuth-Yggdrasil-API/clients"
	"github.com/lnb/HRPAuth-Yggdrasil-API/config"
	"github.com/lnb/HRPAuth-Yggdrasil-API/database"
	"github.com/lnb/HRPAuth-Yggdrasil-API/models"
	"github.com/lnb/HRPAuth-Yggdrasil-API/redis"
	"github.com/lnb/HRPAuth-Yggdrasil-API/utils"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type AuthService struct {
	coreClient *clients.CoreClient
}

// Sentinel errors returned by ProxyRegister so the internal controller can
// map them onto the stable HTTP semantics of /internal/proxy-register
// (MC-Contract hrpauth-yggdrasil-business.yaml).
var (
	// ErrUsernameAlreadyBound: the requested username collides with an
	// account that is not in an open mbe bind window (mbe=0, or already
	// bound to a different mojang_uuid). Armorial accounts have priority.
	ErrUsernameAlreadyBound = errors.New("username already bound")
	// ErrInvalidMojangUUID: the supplied mojang_uuid is missing or malformed.
	ErrInvalidMojangUUID = errors.New("invalid mojang_uuid format")
)

func NewAuthService() *AuthService {
	return &AuthService{
		coreClient: clients.NewCoreClient(),
	}
}

type UserInfo struct {
	UUID      string
	Email     string
	Username  string
	AccountID int
}

// maskTokenShort 对 token 类敏感字段做摘要输出，避免完整凭据落入日志。
func maskTokenShort(s string) string {
	if len(s) <= 16 {
		return "***"
	}
	return s[:8] + "..." + s[len(s)-4:]
}

func (as *AuthService) VerifyCredentials(identifier, password string) (*UserInfo, error) {
	// 1. Try local proxy accounts first
	var account models.Account
	// Search by profile name first
	var profile models.Profile
	if err := database.DB.Where("name = ?", identifier).First(&profile).Error; err == nil {
		if err := database.DB.Where("id = ?", profile.AccountID).First(&account).Error; err == nil {
			if account.CBH == false && account.Password != "" {
				if utils.CheckPasswordHash(password, account.Password) {
					database.DB.Model(&account).Update("last_sign_at", time.Now())
					// Proxy account doesn't have email/UUID until claimed?
					// Use a generated internal UUID for proxy users
					proxyUUID := "proxy-" + strconv.Itoa(account.ID)
					if profile.MojangUUID != nil {
						proxyUUID = *profile.MojangUUID
					}
					return &UserInfo{
						UUID:      proxyUUID,
						Username:  profile.Name,
						AccountID: account.ID,
					}, nil
				}
			}
		}
	}

	// 2. Try Core auth
	user, err := as.coreClient.VerifyCredentials(identifier, password)
	if err != nil {
		return nil, err
	}

	var linkedAccount models.Account
	if err := database.DB.Where("core_user_id = ?", user.UUID).First(&linkedAccount).Error; err == nil {
		linkedAccount.LastSignAt = ptrTime(time.Now())
		database.DB.Model(&linkedAccount).Update("last_sign_at", linkedAccount.LastSignAt)
		// 登录成功时顺便同步一下用户名
		as.getCachedUsername(user.UUID)
	}

	return &UserInfo{
		UUID:      user.UUID,
		Email:     user.Email,
		Username:  user.Username,
		AccountID: linkedAccount.ID,
	}, nil
}

func ptrString(s string) *string {
	return &s
}

func ptrTime(t time.Time) *time.Time {
	return &t
}

func (as *AuthService) RegisterGameAccount(identifier, password, mojangUUID string) (*models.Account, *models.Profile, error) {
	user, err := as.coreClient.VerifyCredentials(identifier, password)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid core credentials: %v", err)
	}

	var account models.Account
	err = database.DB.Where("core_user_id = ?", user.UUID).First(&account).Error
	if err == nil {
		return nil, nil, fmt.Errorf("game account already exists for this user")
	}

	// Validate and clean MojangUUID
	var mUUIDPtr *string
	if mojangUUID != "" {
		mojangUUID = utils.NormalizeMojangUUID(mojangUUID)
		if !utils.IsValidMojangUUID(mojangUUID) {
			return nil, nil, fmt.Errorf("invalid mojang_uuid format")
		}

		var existingProfile models.Profile
		if err := database.DB.Where("mojang_uuid = ?", mojangUUID).First(&existingProfile).Error; err == nil {
			return nil, nil, fmt.Errorf("mojang_uuid already bound to another profile")
		}
		mUUIDPtr = &mojangUUID
	}

	// Check if the username is already taken by another profile
	var existingProfile models.Profile
	if err := database.DB.Where("name = ?", user.Username).First(&existingProfile).Error; err == nil {
		return nil, nil, fmt.Errorf("profile name '%s' is already taken", user.Username)
	}

	// Create Account and default Profile in a transaction
	var profile models.Profile
	err = database.DB.Transaction(func(tx *gorm.DB) error {
		account = models.Account{
			CoreUserID: ptrString(user.UUID),
			// RegisterAt maps to created_at; set it explicitly, otherwise
			// gorm sends the zero time and MySQL strict mode rejects the
			// insert (Error 1292).
			RegisterAt: time.Now(),
		}
		if err := tx.Create(&account).Error; err != nil {
			return err
		}

		profile = models.Profile{
			ID:         utils.GenerateUnsignedUUID(),
			AccountID:  account.ID,
			Name:       user.Username, // Inherit username from Core service
			Model:      "default",
			MojangUUID: mUUIDPtr,
			SkinSync:   true,
			IsDefault:  "yes",
		}
		if err := tx.Create(&profile).Error; err != nil {
			return err
		}
		return nil
	})

	if err != nil {
		return nil, nil, err
	}

	if mUUIDPtr != nil {
		NewSkinSyncService().RequestSkinSync(profile.ID, "register")
	}
	return &account, &profile, nil
}

func (as *AuthService) ProxyRegister(username, password, mojangUUID string) (*models.Account, *models.Profile, error) {
	mojangUUID = utils.NormalizeMojangUUID(mojangUUID)
	if !utils.IsValidMojangUUID(mojangUUID) {
		return nil, nil, ErrInvalidMojangUUID
	}

	var unavailable models.Profile
	if err := database.DB.Unscoped().Where(
		"deleted_at IS NOT NULL AND (id = ? OR mojang_uuid = ?)", mojangUUID, mojangUUID,
	).First(&unavailable).Error; err == nil {
		return nil, nil, ErrUsernameAlreadyBound
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, err
	}

	if account, profile, err := as.findProxyProfile(mojangUUID); !errors.Is(err, gorm.ErrRecordNotFound) {
		return account, profile, err
	}

	var existingProfile models.Profile
	err := database.DB.Where("name = ?", username).First(&existingProfile).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, err
	}
	if err == nil {
		// Another registration may have committed after the UUID lookup.
		if existingProfile.MojangUUID != nil && *existingProfile.MojangUUID == mojangUUID {
			return as.findProxyProfile(mojangUUID)
		}
		// Username collision: either complete an open mbe bind window or
		// reject (Armorial accounts have priority). Restored pre-split semantics
		// (HA-ROADMAP §3.4.2.a): a profile with mbe=1 + unbound mojang_uuid
		// completes its bind window; everything else is username_already_bound.
		if existingProfile.MBE && (existingProfile.MojangUUID == nil || *existingProfile.MojangUUID == "") {
			var existingAccount models.Account
			if err := database.DB.First(&existingAccount, existingProfile.AccountID).Error; err != nil {
				return nil, nil, err
			}
			bind := database.DB.Model(&existingProfile).
				Where("mbe = ? AND (mojang_uuid IS NULL OR mojang_uuid = '')", true).
				Updates(map[string]interface{}{"mojang_uuid": mojangUUID, "mbe": false})
			if bind.Error != nil || bind.RowsAffected == 0 {
				if account, profile, err := as.findProxyProfile(mojangUUID); err == nil {
					return account, profile, nil
				}
				if bind.Error != nil {
					return nil, nil, bind.Error
				}
				return nil, nil, ErrUsernameAlreadyBound
			}
			database.DB.Model(&existingAccount).Update("last_sign_at", time.Now())
			CancelMBETimeout(existingProfile.ID)
			log.Printf("[YGG-SVC] action=proxy_register_mbe_bind profile=%s account=%d mojang_uuid=%s result=success", existingProfile.ID, existingAccount.ID, mojangUUID)
			existingProfile.MojangUUID = &mojangUUID
			existingProfile.MBE = false
			// cbh, password, core_user_id and the profile are preserved; the
			// supplied password is discarded (the account keeps its own
			// credentials).
			NewSkinSyncService().RequestSkinSync(existingProfile.ID, "proxy_register_mbe_bind")
			return &existingAccount, &existingProfile, nil
		}
		return nil, nil, ErrUsernameAlreadyBound
	}

	hash, err := utils.HashPassword(password)
	if err != nil {
		return nil, nil, err
	}

	var account models.Account
	var profile models.Profile
	err = database.DB.Transaction(func(tx *gorm.DB) error {
		account = models.Account{
			Password:   hash,
			CBH:        false, // Proxy registration
			RegisterAt: time.Now(),
		}
		if err := tx.Create(&account).Error; err != nil {
			return err
		}
		// gorm omits zero-value fields that carry a column default on insert
		// (cbh defaults to 1), so the proxy state must be written explicitly.
		if err := tx.Model(&account).UpdateColumn("cbh", false).Error; err != nil {
			return err
		}

		profile = models.Profile{
			ID:         utils.GenerateUnsignedUUID(),
			AccountID:  account.ID,
			Name:       username,
			Model:      "default",
			MojangUUID: &mojangUUID,
			SkinSync:   true,
			IsDefault:  "yes",
		}
		if err := tx.Create(&profile).Error; err != nil {
			return err
		}
		return nil
	})

	if err != nil {
		// The unique Mojang UUID index arbitrates simultaneous first joins and
		// token exchanges. A losing request can use the committed profile.
		if account, profile, lookupErr := as.findProxyProfile(mojangUUID); lookupErr == nil {
			return account, profile, nil
		}
		return nil, nil, err
	}
	NewSkinSyncService().RequestSkinSync(profile.ID, "proxy_register")
	return &account, &profile, nil
}

func (as *AuthService) findProxyProfile(mojangUUID string) (*models.Account, *models.Profile, error) {
	var profile models.Profile
	if err := database.DB.Where("mojang_uuid = ?", mojangUUID).First(&profile).Error; err != nil {
		return nil, nil, err
	}
	var account models.Account
	if err := database.DB.First(&account, profile.AccountID).Error; err != nil {
		// A missing account for an existing profile is not an unbound UUID.
		return nil, nil, fmt.Errorf("cannot load account for bound Mojang profile: %v", err)
	}
	NewSkinSyncService().RequestSkinSync(profile.ID, "proxy_register")
	return &account, &profile, nil
}

func (as *AuthService) getCachedUsername(coreUserID string) string {
	ctx := context.Background()
	key := config.AppConfig.Redis.Prefix + "username:" + coreUserID
	val, err := redis.Client.Get(ctx, key).Result()
	if err == nil {
		return val
	}

	// Not in Redis, fetch from Core
	user, err := as.coreClient.GetUserInfo(coreUserID)
	if err != nil {
		// 如果核心服务返回 404，说明用户已被删除，同步清理本地记录
		if strings.Contains(err.Error(), "status 404") {
			log.Printf("[YGG-SVC] user %s not found in core, deleting local account", coreUserID)
			as.DeleteAccount(coreUserID)
		}
		log.Printf("[YGG-SVC] failed to fetch user info from core for %s: %v", coreUserID, err)
		return ""
	}

	// Update Redis (10 minutes)
	redis.Client.Set(ctx, key, user.Username, 10*time.Minute)

	// Update local Database
	var account models.Account
	if err := database.DB.Where("core_user_id = ?", coreUserID).First(&account).Error; err == nil {
		as.syncProfileNameToUsername(account.ID, user.Username)
	}

	return user.Username
}

// syncProfileNameToUsername follows a core username change by renaming the
// account's DEFAULT profile only (author decision D3, revised for Model B:
// under one-account-N-profiles the extra characters are user-chosen names and
// premium characters take their name from Mojang, so the lazy username pull
// must never rename them). When the new name is already taken by another
// profile, the rename is skipped and the old name kept — uniqueness wins over
// freshness, because a failed unique update would otherwise surface as a raw
// database error on every refresh.
func (as *AuthService) syncProfileNameToUsername(accountID int, username string) {
	profile := as.GetDefaultProfile(accountID)
	if profile == nil {
		return // no profile yet; nothing to rename
	}
	if profile.Name == username {
		return
	}

	var conflict models.Profile
	if err := database.DB.Where("name = ? AND id <> ?", username, profile.ID).First(&conflict).Error; err == nil {
		log.Printf("[YGG-SVC] action=profile_rename account=%d from=%s to=%s result=skipped reason=name_taken", accountID, profile.Name, username)
		return
	}

	if err := database.DB.Model(&models.Profile{}).Where("id = ?", profile.ID).Update("name", username).Error; err != nil {
		// Lost a race against the unique name index: treat like a conflict.
		log.Printf("[YGG-SVC] action=profile_rename account=%d from=%s to=%s result=failed err=%v", accountID, profile.Name, username, err)
		return
	}
	log.Printf("[YGG-SVC] action=profile_rename account=%d from=%s to=%s result=success", accountID, profile.Name, username)
}

func (as *AuthService) DeleteAccount(coreUserID string) error {
	return database.DB.Transaction(func(tx *gorm.DB) error {
		var account models.Account
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("core_user_id = ?", coreUserID).First(&account).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}

		// Let the profile worker retain UUID reservations and queue file cleanup
		// before the account's foreign keys can cascade through pending profiles.
		var pending int64
		if err := tx.Unscoped().Model(&models.Profile{}).
			Where("account_id = ? AND deleted_at IS NOT NULL", account.ID).Count(&pending).Error; err != nil {
			return err
		}
		if pending > 0 {
			return nil
		}
		return tx.Delete(&account).Error
	})
}

// CleanupInactiveBotUsers removes accounts with cbh=0 that haven't signed in for 30 days.
func (as *AuthService) CleanupInactiveBotUsers() int {
	cutoff := time.Now().Add(-30 * 24 * time.Hour)

	var candidates []models.Account
	// Find accounts with cbh=0, and either no sign-in or sign-in > 30 days ago.
	// We also check created_at for users who never signed in.
	if err := database.DB.Where("cbh = 0 AND created_at < ? AND (last_sign_at IS NULL OR last_sign_at < ?)",
		cutoff, cutoff).Find(&candidates).Error; err != nil {
		log.Printf("[cleanup] failed to query candidates: %v", err)
		return 0
	}

	deleted := 0
	for _, a := range candidates {
		if err := database.DB.Delete(&a).Error; err != nil {
			log.Printf("[cleanup] ERROR deleting account id=%d: %v", a.ID, err)
			continue
		}
		deleted++
	}
	if len(candidates) > 0 {
		log.Printf("[cleanup] scanned %d proxy accounts, deleted %d", len(candidates), deleted)
	}
	return deleted
}

type ProfileInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Model     string `json:"model,omitempty"`
	IsDefault bool   `json:"is_default"`
}

// GetDefaultProfile returns the account's default profile: the row marked
// is_default='yes'; when none is marked (legacy or partial data) it falls
// back to the system default — the first profile in natural `id` order, i.e.
// the plain MySQL arrangement.
func (as *AuthService) GetDefaultProfile(accountID int) *models.Profile {
	profile, _ := as.defaultProfile(accountID)
	return profile
}

func (as *AuthService) defaultProfile(accountID int) (*models.Profile, error) {
	if accountID == 0 {
		return nil, nil
	}
	var profile models.Profile
	err := database.DB.Where("account_id = ? AND is_default = ?", accountID, "yes").First(&profile).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = database.DB.Where("account_id = ?", accountID).Order("id ASC").First(&profile).Error
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &profile, nil
}

// ResolveActionProfile picks the profile an operation applies to: the
// explicitly requested one when owned by the account, otherwise the default
// profile. Returns nil when the requested id is unknown to the account.
func (as *AuthService) ResolveActionProfile(accountID int, requestedProfileID string) *models.Profile {
	if requestedProfileID == "" {
		return as.GetDefaultProfile(accountID)
	}
	var profile models.Profile
	if err := database.DB.Where("id = ? AND account_id = ?", requestedProfileID, accountID).
		First(&profile).Error; err != nil {
		return nil
	}
	return &profile
}

func (as *AuthService) GetUserProfiles(accountID int) []ProfileInfo {
	var profiles []models.Profile
	if accountID == 0 {
		return nil
	}

	var account models.Account
	if err := database.DB.Where("id = ?", accountID).First(&account).Error; err == nil && account.CoreUserID != nil {
		// 懒加载：确保用户名是最新的
		as.getCachedUsername(*account.CoreUserID)
	}

	if err := database.DB.Where("account_id = ?", accountID).Find(&profiles).Error; err != nil {
		return nil
	}

	result := make([]ProfileInfo, 0, len(profiles))
	for _, p := range profiles {
		pi := ProfileInfo{
			ID:        p.ID,
			Name:      p.Name,
			IsDefault: p.IsDefault == "yes",
		}
		if p.Model != "" {
			pi.Model = p.Model
		}
		result = append(result, pi)
	}
	return result
}

func (as *AuthService) CreateToken(accessToken, clientToken string, accountID int, profileID string, expiresInDays int) bool {
	return as.createToken(accessToken, clientToken, accountID, profileID, expiresInDays, nil)
}

func (as *AuthService) createToken(accessToken, clientToken string, accountID int, profileID string, expiresInDays int, family *string) bool {
	revoked := as.EnforceTokenLimit(accountID)
	if revoked > 0 {
		log.Printf("[YGG-SVC] action=create_token account=%d profile=%s revoked_old=%d", accountID, profileID, revoked)
	}

	token := models.Token{
		DesktopFamily:     family,
		AccessToken:       accessToken,
		ClientToken:       clientToken,
		AccountID:         accountID,
		SelectedProfileID: profileID,
		IssuedAt:          utils.CurrentTimestampMillis(),
		ExpiresInDays:     expiresInDays,
		State:             "valid",
	}
	err := database.DB.Transaction(func(tx *gorm.DB) error {
		if err := lockProfileAccount(tx, accountID); err != nil {
			return err
		}

		var profile models.Profile
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND account_id = ?", profileID, accountID).First(&profile).Error; err != nil {
			return err
		}
		return tx.Create(&token).Error
	})
	if err != nil {
		log.Printf("[YGG-SVC] action=create_token account=%d profile=%s result=failed err=%v", accountID, profileID, err)
		return false
	}
	log.Printf("[YGG-SVC] action=create_token account=%d profile=%s token_id=%d access_token=%s", accountID, profileID, token.ID, maskTokenShort(accessToken))
	return true
}

func (as *AuthService) EnforceTokenLimit(accountID int) int64 {
	limit := config.AppConfig.Yggdrasil.Security.MaxTokensPerUser
	if limit <= 0 {
		limit = 10
	}

	var count int64
	if err := database.DB.Model(&models.Token{}).
		Where("account_id = ? AND state = ?", accountID, "valid").
		Count(&count).Error; err != nil {
		log.Printf("[token-limit] count failed for account=%d: %v", accountID, err)
		return 0
	}
	if count < int64(limit) {
		return 0
	}

	toRevoke := count - int64(limit) + 1
	var oldest []models.Token
	if err := database.DB.
		Where("account_id = ? AND state = ?", accountID, "valid").
		Order("issued_at ASC").
		Limit(int(toRevoke)).
		Find(&oldest).Error; err != nil {
		log.Printf("[token-limit] select oldest failed: %v", err)
		return 0
	}

	if len(oldest) == 0 {
		return 0
	}

	ids := make([]int, 0, len(oldest))
	for _, t := range oldest {
		ids = append(ids, t.ID)
	}

	res := database.DB.Model(&models.Token{}).
		Where("id IN ? AND state = ?", ids, "valid").
		Update("state", "invalid")
	if res.Error != nil {
		log.Printf("[token-limit] revoke failed: %v", res.Error)
		return 0
	}
	return res.RowsAffected
}

func (as *AuthService) InvalidateToken(accessToken string) bool {
	result := database.DB.Model(&models.Token{}).
		Where("access_token = ?", accessToken).
		Update("state", "invalid")
	if result.Error == nil {
		log.Printf("[YGG-SVC] action=invalidate_token access_token=%s rows=%d", maskTokenShort(accessToken), result.RowsAffected)
	}
	return result.Error == nil
}

func (as *AuthService) InvalidateAllAccountTokens(accountID int) bool {
	result := database.DB.Model(&models.Token{}).
		Where("account_id = ? AND state = ?", accountID, "valid").
		Update("state", "invalid")
	if result.Error == nil {
		log.Printf("[YGG-SVC] action=invalidate_all_tokens account=%d rows=%d", accountID, result.RowsAffected)
	}
	return result.Error == nil
}

func (as *AuthService) GetValidTokenByClientToken(accountID int, clientToken string) *models.Token {
	if clientToken == "" {
		return nil
	}
	var token models.Token
	result := database.DB.Where("desktop_family IS NULL AND account_id = ? AND client_token = ? AND state = ?",
		accountID, clientToken, "valid").First(&token)
	if result.Error != nil {
		return nil
	}
	nowMillis := utils.CurrentTimestampMillis()
	expiryMillis := token.IssuedAt + int64(token.ExpiresInDays)*24*60*60*1000
	if nowMillis > expiryMillis {
		as.InvalidateToken(token.AccessToken)
		return nil
	}
	return &token
}

func (as *AuthService) ValidateToken(accessToken string, clientToken string) *models.Token {
	return as.validateToken(accessToken, clientToken, false)
}

func (as *AuthService) ValidateGameToken(accessToken, clientToken string) *models.Token {
	return as.validateToken(accessToken, clientToken, true)
}

func (as *AuthService) validateToken(accessToken, clientToken string, game bool) *models.Token {
	var token models.Token
	result := database.DB.Where("access_token = ? AND state = ?", accessToken, "valid").First(&token)
	if result.Error == nil {
		if token.AccessToken != accessToken {
			return nil
		}
		if token.DesktopFamily != nil && (!game || !as.familyActive(token.SelectedProfileID, token.AccountID, *token.DesktopFamily)) {
			return nil
		}
		if clientToken != "" && clientToken != token.ClientToken {
			return nil
		}

		nowMillis := utils.CurrentTimestampMillis()
		expiryMillis := token.IssuedAt + int64(token.ExpiresInDays)*24*60*60*1000
		if nowMillis > expiryMillis {
			as.InvalidateToken(accessToken)
			return nil
		}
		return &token
	}

	// Not a local token, try Core auth for OAuth2 tokens
	user, err := as.coreClient.VerifyToken(accessToken)
	if err != nil {
		return nil
	}

	var account models.Account
	if err := database.DB.Where("core_user_id = ?", user.UUID).First(&account).Error; err != nil {
		return nil
	}

	// Return a virtual token for Core-validated access
	return &models.Token{
		AccessToken: accessToken,
		AccountID:   account.ID,
		State:       "valid",
	}
}

func (as *AuthService) ValidateTokenForRefresh(accessToken string, clientToken string) *models.Token {
	var token models.Token
	result := database.DB.Where("desktop_family IS NULL AND access_token = ? AND state IN ?", accessToken, []string{"valid", "temporarily_invalid"}).
		First(&token)
	if result.Error != nil {
		return nil
	}

	if clientToken != "" && clientToken != token.ClientToken {
		return nil
	}

	nowMillis := utils.CurrentTimestampMillis()
	expiryMillis := token.IssuedAt + int64(token.ExpiresInDays)*24*60*60*1000
	if nowMillis > expiryMillis {
		as.InvalidateToken(accessToken)
		return nil
	}

	return &token
}

func (as *AuthService) RefreshTokenExpiry(accessToken string, expiresInDays int) bool {
	nowMillis := utils.CurrentTimestampMillis()
	result := database.DB.Model(&models.Token{}).
		Where("access_token = ?", accessToken).
		Updates(map[string]interface{}{
			"issued_at":       nowMillis,
			"expires_in_days": expiresInDays,
		})
	return result.Error == nil
}

func (as *AuthService) MarkOtherClientTokensTemporarilyInvalid(accountID int, currentClientToken string) int64 {
	result := database.DB.Model(&models.Token{}).
		Where("account_id = ? AND client_token != ? AND state = ?", accountID, currentClientToken, "valid").
		Update("state", "temporarily_invalid")
	if result.Error != nil {
		return 0
	}
	return result.RowsAffected
}

func (as *AuthService) CleanupExpiredTokens() int64 {
	nowMillis := utils.CurrentTimestampMillis()
	cutoff := nowMillis - int64(config.AppConfig.Yggdrasil.Security.TokenExpiryDays+1)*24*60*60*1000
	result := database.DB.Where("state = ? OR issued_at < ?", "invalid", cutoff).
		Delete(&models.Token{})
	if result.Error != nil {
		return 0
	}
	return result.RowsAffected
}

func (as *AuthService) GetProfileByID(profileID string) *ProfileInfo {
	profile, _ := as.LookupProfileByID(profileID)
	return profile
}

// LookupProfileByID lets callers distinguish absence from a failed lookup.
func (as *AuthService) LookupProfileByID(profileID string) (*ProfileInfo, error) {
	var profile models.Profile
	if err := database.DB.Where("id = ?", profileID).First(&profile).Error; err != nil {
		return nil, err
	}

	var account models.Account
	if err := database.DB.Where("id = ?", profile.AccountID).First(&account).Error; err == nil && account.CoreUserID != nil {
		// 懒加载：确保用户名是最新的
		as.getCachedUsername(*account.CoreUserID)
		// 重新拉取以获取最新 Name
		database.DB.Where("id = ?", profileID).First(&profile)
	}

	return &ProfileInfo{
		ID:    profile.ID,
		Name:  profile.Name,
		Model: profile.Model,
	}, nil
}

func (as *AuthService) IsProfileOwnedByAccount(profileID string, accountID int) bool {
	if accountID == 0 {
		return false
	}

	var profile models.Profile
	if err := database.DB.Where("id = ? AND account_id = ?", profileID, accountID).First(&profile).Error; err != nil {
		return false
	}
	return true
}

func (as *AuthService) CreateSession(profileID, serverID, ip string) bool {
	return as.CreateBoundSession(profileID, serverID, ip, nil)
}

func (as *AuthService) CreateBoundSession(profileID, serverID, ip string, family *string) bool {
	err := database.DB.Transaction(func(tx *gorm.DB) error {
		var profile models.Profile
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", profileID).First(&profile).Error; err != nil {
			return err
		}

		var session models.Session
		err := tx.Where("profile_id = ? AND server_id = ?", profileID, serverID).First(&session).Error
		expiresAt := time.Now().Add(time.Duration(config.AppConfig.Yggdrasil.Security.SessionExpirySeconds) * time.Second)
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			return tx.Create(&models.Session{
				ProfileID: profileID, ServerID: serverID, IP: ip, ExpiresAt: expiresAt, DesktopFamily: family,
			}).Error
		case err != nil:
			return err
		default:
			return tx.Model(&session).Updates(map[string]any{"ip": ip, "expires_at": expiresAt, "desktop_family": family}).Error
		}
	})
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		log.Printf("[YGG-SVC] action=create_session profile=%s server=%s result=failed err=%v", profileID, serverID, err)
	}
	return err == nil
}

func (as *AuthService) GetSessionByProfileAndServer(profileName, serverID string) *models.Session {
	var session models.Session
	err := database.DB.Transaction(func(tx *gorm.DB) error {
		var profile models.Profile
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("name = ?", profileName).First(&profile).Error; err != nil {
			return err
		}
		if err := tx.Where("profile_id = ? AND server_id = ?", profile.ID, serverID).First(&session).Error; err != nil {
			return err
		}
		if session.DesktopFamily != nil && !session.ExpiresAt.After(time.Now()) {
			return gorm.ErrRecordNotFound
		}
		session.ExpiresAt = time.Now().Add(time.Duration(config.AppConfig.Yggdrasil.Security.SessionExpirySeconds) * time.Second)
		return tx.Model(&session).Update("expires_at", session.ExpiresAt).Error
	})
	if err != nil {
		return nil
	}
	if session.DesktopFamily != nil && !as.familyActive(session.ProfileID, 0, *session.DesktopFamily) {
		return nil
	}
	return &session
}

func (as *AuthService) CleanupExpiredSessions() int64 {
	result := database.DB.Where("expires_at < ?", time.Now().Add(-24*time.Hour)).
		Delete(&models.Session{})
	if result.Error != nil {
		return 0
	}
	return result.RowsAffected
}

func (as *AuthService) IsLoginRateLimited(identifier string) bool {
	cfg := config.AppConfig.Security
	key := fmt.Sprintf("%slogin_attempts:%s", config.AppConfig.Redis.Prefix, identifier)

	ctx := context.Background()
	countStr, err := redis.Client.Get(ctx, key).Result()
	if err != nil {
		return false
	}

	count, err := strconv.Atoi(countStr)
	if err != nil {
		return false
	}

	return count >= cfg.RateLimitMaxAttempts
}

func (as *AuthService) RecordLoginAttempt(identifier string, success bool) {
	cfg := config.AppConfig.Security
	key := fmt.Sprintf("%slogin_attempts:%s", config.AppConfig.Redis.Prefix, identifier)
	window := time.Duration(cfg.RateLimitWindowSec) * time.Second

	ctx := context.Background()

	if success {
		redis.Client.Del(ctx, key)
		return
	}

	pipe := redis.Client.TxPipeline()
	pipe.Incr(ctx, key)
	pipe.Expire(ctx, key, window)
	_, _ = pipe.Exec(ctx)
}

func (as *AuthService) GetProfileByName(name string) *models.Profile {
	var profile models.Profile
	if err := database.DB.Where("name = ?", name).First(&profile).Error; err != nil {
		return nil
	}
	return &profile
}
