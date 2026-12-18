package models

import (
	"time"

	"github.com/lnb/HRPAuth-Yggdrasil-API/config"
	"gorm.io/gorm"
)

// Token represents the Yggdrasil authentication token.
// Moved from core to Yggdrasil API provider.
type Token struct {
	DesktopFamily     *string   `gorm:"column:desktop_family;default:null" json:"-"`
	ID                int       `gorm:"primaryKey;autoIncrement;column:id"`
	AccessToken       string    `gorm:"type:varchar(255);uniqueIndex;column:access_token"`
	ClientToken       string    `gorm:"type:varchar(255);index:idx_tokens_client_token;column:client_token"`
	AccountID         int       `gorm:"column:account_id;index"`
	SelectedProfileID string    `gorm:"type:varchar(32);column:selected_profile_id;index"`
	IssuedAt          int64     `gorm:"type:bigint(20);column:issued_at"`
	ExpiresInDays     int       `gorm:"default:15;column:expires_in_days"`
	State             string    `gorm:"type:enum('valid','temporarily_invalid','invalid');default:'valid';column:state"`
	CreatedAt         time.Time `gorm:"column:created_at"`
}

func (Token) TableName() string {
	return config.AppConfig.Database.TablePrefix + "tokens"
}

// Session represents the Yggdrasil join/hasJoined session.
// Moved from core to Yggdrasil API provider.
type Session struct {
	DesktopFamily *string   `gorm:"column:desktop_family;default:null" json:"-"`
	ID            int       `gorm:"primaryKey;autoIncrement;column:id"`
	ProfileID     string    `gorm:"type:varchar(32);column:profile_id;index"`
	ServerID      string    `gorm:"type:varchar(255);column:server_id;index:idx_sessions_server_id"`
	IP            string    `gorm:"type:varchar(45);column:ip"`
	CreatedAt     time.Time `gorm:"column:created_at"`
	ExpiresAt     time.Time `gorm:"column:expires_at;index:idx_sessions_expires_at"`
}

func (Session) TableName() string {
	return config.AppConfig.Database.TablePrefix + "sessions"
}

// ProfileKey represents the chat-signing key pair issued to a user for the
// Minecraft Profile Key feature.
// Moved from core to Yggdrasil API provider.
type ProfileKey struct {
	ID                 int       `gorm:"primaryKey;autoIncrement;column:id"`
	ProfileID          string    `gorm:"type:varchar(32);column:profile_id;uniqueIndex:uk_profile_keys_profile_id"`
	PublicKey          string    `gorm:"type:text;column:public_key"`
	PrivateKey         string    `gorm:"type:text;column:private_key"`
	PublicKeySignature string    `gorm:"type:text;column:public_key_signature"`
	ExpiresAt          time.Time `gorm:"column:expires_at;index:idx_profile_keys_expires_at"`
	RefreshedAfter     time.Time `gorm:"column:refreshed_after"`
	CreatedAt          time.Time `gorm:"column:created_at"`
	UpdatedAt          time.Time `gorm:"column:updated_at"`
}

func (ProfileKey) TableName() string {
	return config.AppConfig.Database.TablePrefix + "profile_keys"
}

// --- DTOs for Core API Communication ---

// Account represents the game-account bridge to a core user.
// Under Model B (migration 000004) one account owns N profiles and the
// premium identity (mojang_uuid / mbe / skin_sync / skin_sync_mark) lives on
// the profiles; the account keeps only the bridge + credential fields.
type Account struct {
	ID         int        `gorm:"primaryKey;autoIncrement;column:id"`
	CoreUserID *string    `gorm:"type:varchar(32);uniqueIndex;column:core_user_id"`
	Password   string     `gorm:"type:varchar(255);column:password"`             // Only for proxy accounts
	CBH        bool       `gorm:"type:tinyint(1);not null;default:1;column:cbh"` // 1 = Human, 0 = Proxy/Bot
	RegisterAt time.Time  `gorm:"column:created_at"`
	LastSignAt *time.Time `gorm:"column:last_sign_at"`
	UpdatedAt  time.Time  `gorm:"column:updated_at"`
}

func (Account) TableName() string {
	return config.AppConfig.Database.TablePrefix + "accounts"
}

// Profile represents a Minecraft character.
// Under Model B each profile carries its own premium identity:
//   - MojangUUID: bound official uuid for THIS character (NULL = unbound).
//   - MBE: per-profile Mojang bind window flag.
//   - SkinSync / SkinSyncMark: per-profile official-skin mirroring state.
//   - IsDefault: "yes" for exactly one profile per account (the default
//     selection used when a client does not pick a profile explicitly).
type Profile struct {
	ID           string         `gorm:"primaryKey;type:varchar(32);column:id"`
	AccountID    int            `gorm:"column:account_id;index"`
	Name         string         `gorm:"type:varchar(30);column:name"`
	Model        string         `gorm:"type:enum('default','slim');default:'default';column:model"`
	MojangUUID   *string        `gorm:"type:varchar(32);charset:utf8mb4;collate:ascii_bin;column:mojang_uuid;uniqueIndex:uk_profiles_mojang_uuid"`
	MBE          bool           `gorm:"type:tinyint(1);not null;default:0;column:mbe"`
	SkinSync     bool           `gorm:"type:tinyint(1);not null;default:1;column:skin_sync"`
	SkinSyncMark *string        `gorm:"type:varchar(128);column:skin_sync_mark"`
	IsDefault    string         `gorm:"type:enum('yes','no');not null;default:'no';column:is_default;index:idx_profiles_account_default"`
	CreatedAt    time.Time      `gorm:"column:created_at"`
	UpdatedAt    time.Time      `gorm:"column:updated_at"`
	DeletedAt    gorm.DeletedAt `gorm:"column:deleted_at;index:idx_profiles_deleted_at"`
}

func (Profile) TableName() string {
	return config.AppConfig.Database.TablePrefix + "profiles"
}

// ProfileProperty represents dynamic attributes of a profile (e.g., textures).
type ProfileProperty struct {
	ID         int    `gorm:"primaryKey;autoIncrement;column:id"`
	ProfileID  string `gorm:"type:varchar(32);column:profile_id;index"`
	Name       string `gorm:"type:varchar(255);column:name"`
	Value      string `gorm:"type:text;column:value"`
	Signature  string `gorm:"type:text;column:signature"`
	DeleteWhen int64  `gorm:"type:bigint;not null;default:0;column:delete_when"`
}

func (ProfileProperty) TableName() string {
	return config.AppConfig.Database.TablePrefix + "profile_properties"
}

type MigrationJournal struct {
	MigrationID  string     `gorm:"type:varchar(36);primaryKey;column:migration_id"`
	Digest       string     `gorm:"type:char(64);column:digest"`
	Status       string     `gorm:"type:varchar(32);column:status"`
	Stage        string     `gorm:"type:varchar(32);column:stage"`
	FailureCode  string     `gorm:"type:varchar(64);column:failure_code"`
	CoreUID      string     `gorm:"type:varchar(32);column:core_uid"`
	CoreUUID     string     `gorm:"type:varchar(32);column:core_uuid"`
	CoreCreated  bool       `gorm:"column:core_created"`
	AccountID    *uint      `gorm:"column:account_id"`
	ProfileID    string     `gorm:"type:varchar(32);column:profile_id"`
	ProfileName  string     `gorm:"type:varchar(30);column:profile_name"`
	CommittedAt  *time.Time `gorm:"column:committed_at"`
	RolledBackAt *time.Time `gorm:"column:rolled_back_at"`
	CreatedAt    time.Time  `gorm:"column:created_at"`
	UpdatedAt    time.Time  `gorm:"column:updated_at"`
}

func (MigrationJournal) TableName() string {
	return config.AppConfig.Database.TablePrefix + "migration_journal"
}

// TextureInfo represents the texture details in Yggdrasil property.
type TextureInfo struct {
	URL      string                 `json:"url"`
	Metadata map[string]interface{} `json:"metadata,omitempty"`
}

// TexturePayload represents the JSON payload of the "textures" property.
type TexturePayload struct {
	Timestamp   int64                  `json:"timestamp"`
	ProfileID   string                 `json:"profileId"`
	ProfileName string                 `json:"profileName"`
	Textures    map[string]TextureInfo `json:"textures"`
}

// --- DTOs for Core API Communication ---

type User struct {
	UID        uint   `json:"uid"`
	UUID       string `json:"uuid"`
	Email      string `json:"email"`
	Username   string `json:"username"`
	Permission int    `json:"permission"`
}
