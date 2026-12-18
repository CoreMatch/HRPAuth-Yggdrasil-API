package services

import (
	"errors"
	"log"
	"strings"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/lnb/HRPAuth-Yggdrasil-API/clients"
	"github.com/lnb/HRPAuth-Yggdrasil-API/config"
	"github.com/lnb/HRPAuth-Yggdrasil-API/database"
	"github.com/lnb/HRPAuth-Yggdrasil-API/models"
	"github.com/lnb/HRPAuth-Yggdrasil-API/utils"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PlayerService 负责读取 / 修改当前调用者对应的 Game Account 与 Player Profile。
// Model B: 每个账号可以有多个 profile，premium 身份字段 (mbe / mojang_uuid /
// skin_sync / skin_sync_mark) 挂在 profiles 表上；本服务的操作端点接受可选
// profile_id，未指定时作用于默认 profile。
type PlayerService struct {
	coreClient *clients.CoreClient
	authSvc    *AuthService
}

func NewPlayerService() *PlayerService {
	return &PlayerService{
		coreClient: clients.NewCoreClient(),
		authSvc:    NewAuthService(),
	}
}

// PlayerInfo 是 SDK 期望的 Game Account 摘要。mbe / mojang_uuid / skin_sync
// 反映 profile (请求选中的或系统默认的) 的 premium 身份状态。
type PlayerInfo struct {
	UID        string `json:"uid"`         // Core 用户的 UUID (字符串)
	AccountID  int    `json:"account_id"`  // 本仓库 accounts.id
	ProfileID  string `json:"profile_id"`  // 摘要来源 profile 的 id
	MBE        bool   `json:"mbe"`         // 该 profile 是否已开启 Mojang bind 流程
	MojangUUID string `json:"mojang_uuid"` // 已绑定时为 32 位 hex；否则空串
	CBH        bool   `json:"cbh"`         // 1 = 已被人认领 (非 bot)
	SkinSync   bool   `json:"skin_sync"`   // 绑定后是否自动同步正版官方皮肤
}

// ErrAccountNotBound 当 Bearer token 无法映射到本地账号时返回。
var ErrAccountNotBound = errors.New("player account not linked")
var ErrCoreTokenInvalid = errors.New("Core token verification failed")

var (
	ErrProfileAlreadyExists   = errors.New("profile already exists")
	ErrProfileCreationDenied  = errors.New("profile creation denied for this account")
	ErrProfileLimitExceeded   = errors.New("profile limit exceeded for this account")
	ErrProfileUUIDInvalid     = errors.New("invalid profile uuid")
	ErrProfileUUIDConflict    = errors.New("profile uuid already exists")
	ErrProfileNameConflict    = errors.New("profile name already exists")
	ErrProfileNameUnavailable = errors.New("profile name unavailable")
	ErrActionProfileNotFound  = errors.New("requested profile not found for this account")
)

type GameProfile struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Model string `json:"model,omitempty"`
}

// ResolveAccount 通过 Bearer token 解析到本地 accounts 行。
// token 可以是本仓库的 Yggdrasil AccessToken，也可以是 Armorial Core 的 OAuth2 AccessToken。
func (ps *PlayerService) ResolveAccount(bearer string) (*models.Account, error) {
	bearer = strings.TrimSpace(bearer)
	if bearer == "" {
		return nil, ErrAccountNotBound
	}
	tok := ps.authSvc.ValidateToken(bearer, "")
	if tok == nil || tok.AccountID == 0 {
		return nil, ErrAccountNotBound
	}
	var account models.Account
	if err := database.DB.First(&account, tok.AccountID).Error; err != nil {
		return nil, ErrAccountNotBound
	}
	return &account, nil
}

// GetProfile verifies the caller with Core and returns the account's default
// profile (nil when neither the local account nor any profile exists yet).
func (ps *PlayerService) GetProfile(bearer string) (*GameProfile, error) {
	user, err := ps.coreClient.VerifyToken(strings.TrimSpace(bearer))
	if err != nil || user == nil || user.UUID == "" {
		return nil, ErrCoreTokenInvalid
	}
	return ps.GetProfileForCoreUser(user.UUID)
}

func (ps *PlayerService) GetProfileForCoreUser(uuid string) (*GameProfile, error) {
	var account models.Account
	err := database.DB.Where("core_user_id = ?", uuid).First(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	profile, err := ps.authSvc.defaultProfile(account.ID)
	if err != nil || profile == nil {
		return nil, err
	}
	return &GameProfile{ID: profile.ID, Name: profile.Name, Model: profile.Model}, nil
}

// CreateProfile adds a profile to the caller's account (creating the local
// account first when missing), capped by
// yggdrasil.limits.max_profiles_per_account. The account's first profile
// becomes the system default. profileName is the Mojang username looked up in
// mojang mode or the caller-supplied name in random/custom mode; empty falls
// back to the Core username (usable for the first profile only — profile
// names are globally unique).
func (ps *PlayerService) CreateProfile(bearer, profileID, profileName string) (*GameProfile, error) {
	user, coreErr := ps.coreClient.VerifyToken(strings.TrimSpace(bearer))
	if coreErr != nil || user == nil || user.UUID == "" {
		return nil, ErrCoreTokenInvalid
	}

	profileID = normalizeProfileUUID(profileID)
	if profileID == "" {
		return nil, ErrProfileUUIDInvalid
	}

	if profileName == "" {
		profileName = user.Username
	}
	if profileName == "" || len(profileName) > 30 {
		return nil, ErrProfileNameUnavailable
	}

	var profile models.Profile

	txErr := database.DB.Transaction(func(tx *gorm.DB) error {
		newAccount := models.Account{
			CoreUserID: &user.UUID,
			CBH:        true,
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "core_user_id"}},
			DoNothing: true,
		}).Create(&newAccount).Error; err != nil {
			return err
		}

		var lockedAccount models.Account
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("core_user_id = ?", user.UUID).First(&lockedAccount).Error; err != nil {
			return err
		}

		var existing models.Profile
		var count int64
		if err := tx.Unscoped().Model(&models.Profile{}).
			Where("account_id = ?", lockedAccount.ID).Count(&count).Error; err != nil {
			return err
		}
		maxProfiles := config.AppConfig.Yggdrasil.Limits.MaxProfilesPerAccount
		if maxProfiles >= 0 && count >= int64(maxProfiles) {
			return ErrProfileLimitExceeded
		}

		if !lockedAccount.CBH {
			return ErrProfileCreationDenied
		}

		if profileName != "" {
			var uuidOwner models.Profile
			err := tx.Unscoped().Where("mojang_uuid = ?", profileID).First(&uuidOwner).Error
			if err == nil {
				return ErrProfileUUIDConflict
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}

		if err := tx.Unscoped().Where("id = ?", profileID).First(&existing).Error; err == nil {
			return ErrProfileUUIDConflict
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := tx.Unscoped().Where("name = ?", profileName).First(&existing).Error; err == nil {
			return ErrProfileNameConflict
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		profile = models.Profile{
			ID:        profileID,
			AccountID: lockedAccount.ID,
			Name:      profileName,
			Model:     "default",
			IsDefault: "no",
		}
		// 账号的第一个 profile 即系统默认 (is_default=yes)。
		var activeCount int64
		if err := tx.Model(&models.Profile{}).Where("account_id = ?", lockedAccount.ID).Count(&activeCount).Error; err != nil {
			return err
		}
		if activeCount == 0 {
			profile.IsDefault = "yes"
		}
		return tx.Create(&profile).Error
	})
	if txErr != nil {
		var mysqlErr *mysqlDriver.MySQLError
		if errors.As(txErr, &mysqlErr) && mysqlErr.Number == 1062 {
			if strings.Contains(strings.ToLower(mysqlErr.Message), "name") {
				return nil, ErrProfileNameConflict
			}
			return nil, ErrProfileUUIDConflict
		}
		return nil, txErr
	}

	return &GameProfile{ID: profile.ID, Name: profile.Name, Model: profile.Model}, nil
}

func normalizeProfileUUID(value string) string {
	value = strings.TrimSpace(value)
	if len(value) == 36 {
		for _, position := range []int{8, 13, 18, 23} {
			if value[position] != '-' {
				return ""
			}
		}
	} else if len(value) != 32 || strings.Contains(value, "-") {
		return ""
	}

	normalized := strings.ToLower(strings.ReplaceAll(value, "-", ""))
	if !utils.IsValidMojangUUID(normalized) {
		return ""
	}
	return normalized
}

// playerInfoFor assembles the PlayerSummary-shaped response from an account
// plus the profile whose premium identity should be surfaced.
func playerInfoFor(account *models.Account, profile *models.Profile) *PlayerInfo {
	info := &PlayerInfo{
		AccountID: account.ID,
		CBH:       account.CBH,
		SkinSync:  true,
	}
	if account.CoreUserID != nil {
		info.UID = *account.CoreUserID
	}
	if profile != nil {
		info.ProfileID = profile.ID
		info.MBE = profile.MBE
		if profile.MojangUUID != nil {
			info.MojangUUID = *profile.MojangUUID
		}
		info.SkinSync = profile.SkinSync
	}
	return info
}

// GetPlayerInfo 根据 Bearer token 返回 Game Account 摘要，身份字段取默认 profile。
func (ps *PlayerService) GetPlayerInfo(bearer string) (*PlayerInfo, error) {
	account, err := ps.ResolveAccount(bearer)
	if err != nil {
		return nil, err
	}
	return playerInfoFor(account, ps.authSvc.GetDefaultProfile(account.ID)), nil
}

// GetPlayerInfoFor 返回以指定 profile ("" = 默认 profile) 为身份来源的摘要。
func (ps *PlayerService) GetPlayerInfoFor(bearer, profileID string) (*PlayerInfo, error) {
	account, err := ps.ResolveAccount(bearer)
	if err != nil {
		return nil, err
	}
	profile := ps.authSvc.ResolveActionProfile(account.ID, profileID)
	if profile == nil {
		return nil, ErrActionProfileNotFound
	}
	return playerInfoFor(account, profile), nil
}

// EnableMojangBind 开启 Mojang bind 流程 (写 mbe=1) 并挂一个 15 分钟自动回收，
// 防止用户开启后忘记绑定。profileID 为空时作用于默认 profile。
func (ps *PlayerService) EnableMojangBind(bearer, profileID string) (*PlayerInfo, error) {
	account, err := ps.ResolveAccount(bearer)
	if err != nil {
		return nil, err
	}
	profile := ps.authSvc.ResolveActionProfile(account.ID, profileID)
	if profile == nil {
		return nil, ErrActionProfileNotFound
	}
	if profile.MojangUUID != nil && *profile.MojangUUID != "" {
		// 已经绑定过；不允许重复开启。
		return playerInfoFor(account, profile), nil
	}
	if err := database.DB.Model(&models.Profile{}).
		Where("id = ?", profile.ID).
		Update("mbe", true).Error; err != nil {
		return nil, err
	}
	RegisterMBETimeout(profile.ID)
	profile.MBE = true
	log.Printf("[YGG-PLAYER] action=mojang_bind_enable account=%d profile=%s mbe=true auto_reset_at=%s", account.ID, profile.ID, MBETimeoutFor(profile.ID).Format("2006-01-02 15:04:05"))
	return playerInfoFor(account, profile), nil
}

// DisableMojangBind 关闭 Mojang bind 流程 (写 mbe=0) 并取消自动回收。
func (ps *PlayerService) DisableMojangBind(bearer, profileID string) (*PlayerInfo, error) {
	account, err := ps.ResolveAccount(bearer)
	if err != nil {
		return nil, err
	}
	profile := ps.authSvc.ResolveActionProfile(account.ID, profileID)
	if profile == nil {
		return nil, ErrActionProfileNotFound
	}
	if err := database.DB.Model(&models.Profile{}).
		Where("id = ?", profile.ID).
		Update("mbe", false).Error; err != nil {
		return nil, err
	}
	CancelMBETimeout(profile.ID)
	profile.MBE = false
	log.Printf("[YGG-PLAYER] action=mojang_bind_disable account=%d profile=%s mbe=false", account.ID, profile.ID)
	return playerInfoFor(account, profile), nil
}

// EnableSkinSync 打开官方皮肤自动同步 (默认状态)。开启后绑定/登录会重新尝试
// 同步；若该 profile 已绑定 mojang_uuid，立即调度一次同步，因此该端点同时充当
// 手动重试入口。
func (ps *PlayerService) EnableSkinSync(bearer, profileID string) (*PlayerInfo, error) {
	account, err := ps.ResolveAccount(bearer)
	if err != nil {
		return nil, err
	}
	profile := ps.authSvc.ResolveActionProfile(account.ID, profileID)
	if profile == nil {
		return nil, ErrActionProfileNotFound
	}
	if err := database.DB.Model(&models.Profile{}).
		Where("id = ?", profile.ID).
		Update("skin_sync", true).Error; err != nil {
		return nil, err
	}
	profile.SkinSync = true
	log.Printf("[YGG-PLAYER] action=skin_sync_enable account=%d profile=%s skin_sync=true", account.ID, profile.ID)
	NewSkinSyncService().RequestSkinSync(profile.ID, "manual_enable")
	return playerInfoFor(account, profile), nil
}

// DisableSkinSync 关闭官方皮肤自动同步并清除同步标记；关闭后绑定与登录都不
// 再触碰该 profile 的贴图。重新开启时会重新从官方档案同步。
func (ps *PlayerService) DisableSkinSync(bearer, profileID string) (*PlayerInfo, error) {
	account, err := ps.ResolveAccount(bearer)
	if err != nil {
		return nil, err
	}
	profile := ps.authSvc.ResolveActionProfile(account.ID, profileID)
	if profile == nil {
		return nil, ErrActionProfileNotFound
	}
	if err := database.DB.Model(&models.Profile{}).
		Where("id = ?", profile.ID).
		Updates(map[string]interface{}{
			"skin_sync":      false,
			"skin_sync_mark": nil,
		}).Error; err != nil {
		return nil, err
	}
	profile.SkinSync = false
	profile.SkinSyncMark = nil
	log.Printf("[YGG-PLAYER] action=skin_sync_disable account=%d profile=%s skin_sync=false", account.ID, profile.ID)
	return playerInfoFor(account, profile), nil
}

// SetDefaultProfile 将指定 profile 标记为账号的默认 profile (is_default=yes)，
// 其余 profile 置为 no。事务保证任何时刻至多一个 yes。
func (ps *PlayerService) SetDefaultProfile(bearer, profileID string) (*PlayerInfo, error) {
	account, err := ps.ResolveAccount(bearer)
	if err != nil {
		return nil, err
	}
	if profileID == "" {
		return nil, ErrActionProfileNotFound
	}
	var target models.Profile
	err = database.DB.Transaction(func(tx *gorm.DB) error {
		if err := lockProfileAccount(tx, account.ID); err != nil {
			return err
		}
		if err := tx.Where("id = ? AND account_id = ?", profileID, account.ID).First(&target).Error; err != nil {
			return profileLookupError(err)
		}
		if target.IsDefault == "yes" {
			return nil
		}
		if err := tx.Model(&models.Profile{}).
			Where("account_id = ? AND is_default = ?", account.ID, "yes").
			Update("is_default", "no").Error; err != nil {
			return err
		}
		return tx.Model(&target).Update("is_default", "yes").Error
	})
	if err != nil {
		return nil, err
	}
	target.IsDefault = "yes"
	log.Printf("[YGG-PLAYER] action=set_default_profile account=%d profile=%s", account.ID, target.ID)
	return playerInfoFor(account, &target), nil
}

// ProfileOwner resolves only live profiles linked to a human Core account.
// Keep the join in one query so a concurrent rebind cannot mix snapshots.
func (ps *PlayerService) ProfileOwner(profileID string) (*string, error) {
	var account models.Account
	ids := database.DB.Model(&models.Profile{}).Select("account_id").Where("id = ?", profileID)
	err := database.DB.Select("core_user_id").Where("id IN (?) AND cbh = ?", ids, true).Take(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil || account.CoreUserID == nil {
		return nil, err
	}
	owner := normalizeProfileUUID(*account.CoreUserID)
	if owner == "" {
		return nil, nil
	}
	return &owner, nil
}
