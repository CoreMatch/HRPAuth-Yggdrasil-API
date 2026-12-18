package services

import (
	"strings"
	"time"

	"github.com/lnb/HRPAuth-Yggdrasil-API/config"
	"github.com/lnb/HRPAuth-Yggdrasil-API/database"
	"github.com/lnb/HRPAuth-Yggdrasil-API/models"
	"github.com/lnb/HRPAuth-Yggdrasil-API/utils"
)

type DesktopSession struct {
	Access   string      `json:"accessToken"`
	Client   string      `json:"clientToken"`
	Selected GameProfile `json:"selectedProfile"`
	Expires  time.Time   `json:"expires_at"`
}

func (ps *PlayerService) DesktopExchange(bearer, id, client string) (*DesktopSession, error) {
	user, family, err := ps.coreClient.DesktopUser(bearer, "minecraft.launch")
	if err != nil {
		return nil, ErrCoreTokenInvalid
	}
	var account models.Account
	if err = database.DB.Where("core_user_id = ?", user.UUID).First(&account).Error; err != nil {
		return nil, ErrActionProfileNotFound
	}
	var p models.Profile
	if err = database.DB.Where("id = ? AND account_id = ?", id, account.ID).First(&p).Error; err != nil || p.ID != id {
		return nil, ErrActionProfileNotFound
	}
	days := config.AppConfig.Yggdrasil.Security.TokenExpiryDays
	token := utils.GenerateAccessToken()
	if !ps.authSvc.createToken(token, client, account.ID, p.ID, days, &family) {
		return nil, ErrActionProfileNotFound
	}
	return &DesktopSession{Access: token, Client: client, Selected: GameProfile{ID: p.ID, Name: p.Name, Model: p.Model}, Expires: time.Now().UTC().AddDate(0, 0, days)}, nil
}

func (as *AuthService) familyActive(profileID string, accountID int, family string) bool {
	var profile models.Profile
	if err := database.DB.Where("id = ?", profileID).First(&profile).Error; err != nil || accountID != 0 && accountID != profile.AccountID {
		return false
	}
	var account models.Account
	if err := database.DB.First(&account, profile.AccountID).Error; err != nil || account.CoreUserID == nil {
		return false
	}
	return as.coreClient.DesktopActive(*account.CoreUserID, family)
}

// TextureAccount is limited to the texture API. Never convert a delegated
// grant into a reusable native token or authorize a game-only session here.
func (as *AuthService) TextureAccount(bearer string) (int, bool) {
	if !strings.HasPrefix(bearer, "sc1_") {
		t := as.ValidateToken(bearer, "")
		if t == nil {
			return 0, false
		}
		return t.AccountID, true
	}
	user, _, err := as.coreClient.DesktopUser(bearer, "minecraft.profiles")
	if err != nil {
		return 0, false
	}
	var account models.Account
	if database.DB.Select("id").Where("core_user_id = ?", user.UUID).First(&account).Error != nil {
		return 0, false
	}
	return account.ID, true
}
