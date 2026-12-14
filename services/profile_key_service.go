package services

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"log"
	"time"

	"github.com/lnb/HRPAuth-Yggdrasil-API/config"
	"github.com/lnb/HRPAuth-Yggdrasil-API/database"
	"github.com/lnb/HRPAuth-Yggdrasil-API/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	profileKeyValidity = 48 * time.Hour
	profileKeyRefresh  = 40 * time.Hour
)

type ProfileKeyResponse struct {
	KeyPair struct {
		PrivateKey string `json:"privateKey"`
		PublicKey  string `json:"publicKey"`
	} `json:"keyPair"`
	PublicKeySignature   string `json:"publicKeySignature"`
	PublicKeySignatureV2 string `json:"publicKeySignatureV2"`
	ExpiresAt            string `json:"expiresAt"`
	RefreshedAfter       string `json:"refreshedAfter"`
}

type PublicKeysResponse struct {
	PlayerCertificateKeys []PublicKeyEntry `json:"playerCertificateKeys"`
	ProfilePropertyKeys   []PublicKeyEntry `json:"profilePropertyKeys"`
	AuthenticationKeys    []PublicKeyEntry `json:"authenticationKeys"`
}

type PublicKeyEntry struct {
	PublicKey string `json:"publicKey"`
}

type IssuedProfileKey struct {
	PublicKey          string
	PrivateKey         string
	PublicKeySignature string
	ExpiresAt          time.Time
	RefreshedAfter     time.Time
}

type ProfileKeyService struct{}

func NewProfileKeyService() *ProfileKeyService {
	return &ProfileKeyService{}
}

// IssueOrRotate issues (or rotates) the chat-signing key pair bound to a
// single profile (Model B: profile_keys is keyed by profiles.id).
func (ps *ProfileKeyService) IssueOrRotate(profileID string, forceRotate bool) (*IssuedProfileKey, error) {
	if profileID == "" {
		return nil, fmt.Errorf("profile id required")
	}

	var issued *IssuedProfileKey
	err := database.DB.Transaction(func(tx *gorm.DB) error {
		var profile models.Profile
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", profileID).First(&profile).Error; err != nil {
			return profileLookupError(err)
		}
		now := time.Now()

		if !forceRotate {
			var existing models.ProfileKey
			err := tx.Where("profile_id = ?", profileID).First(&existing).Error
			if err == nil && existing.ExpiresAt.After(now.Add(profileKeyRefresh)) {
				issued = &IssuedProfileKey{
					PublicKey:          existing.PublicKey,
					PrivateKey:         existing.PrivateKey,
					PublicKeySignature: existing.PublicKeySignature,
					ExpiresAt:          existing.ExpiresAt,
					RefreshedAfter:     existing.RefreshedAfter,
				}
				return nil
			}
		}

		var err error
		issued, err = ps.generateAndSign(now)
		if err != nil {
			return err
		}
		return ps.persist(tx, profileID, issued)
	})
	if err != nil {
		return nil, err
	}
	return issued, nil
}

func (ps *ProfileKeyService) generateAndSign(now time.Time) (*IssuedProfileKey, error) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("failed to generate RSA key pair: %v", err)
	}

	privPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(priv),
	})
	pubPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PUBLIC KEY",
		Bytes: x509.MarshalPKCS1PublicKey(&priv.PublicKey),
	})

	expiresAt := now.Add(profileKeyValidity)
	refreshedAfter := now.Add(profileKeyRefresh)

	signature, err := ps.signPublicKey(expiresAt, pubPEM)
	if err != nil {
		return nil, err
	}

	return &IssuedProfileKey{
		PublicKey:          string(pubPEM),
		PrivateKey:         string(privPEM),
		PublicKeySignature: signature,
		ExpiresAt:          expiresAt,
		RefreshedAfter:     refreshedAfter,
	}, nil
}

func (ps *ProfileKeyService) signPublicKey(expiresAt time.Time, publicKeyPEM []byte) (string, error) {
	privPEM := config.AppConfig.Yggdrasil.Server.SignaturePrivateKey
	if privPEM == "" {
		return "", fmt.Errorf("signature private key not configured")
	}

	block, _ := pem.Decode([]byte(privPEM))
	if block == nil || block.Type != "RSA PRIVATE KEY" {
		return "", fmt.Errorf("invalid RSA private key format")
	}

	privateKey, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return "", fmt.Errorf("failed to parse private key: %v", err)
	}

	payload := fmt.Sprintf("%d%s", expiresAt.UnixMilli(), string(publicKeyPEM))
	hashed := sha1.Sum([]byte(payload))
	signature, err := rsa.SignPKCS1v15(rand.Reader, privateKey, crypto.SHA1, hashed[:])
	if err != nil {
		return "", fmt.Errorf("failed to sign public key: %v", err)
	}

	return base64.StdEncoding.EncodeToString(signature), nil
}

func (ps *ProfileKeyService) persist(tx *gorm.DB, profileID string, issued *IssuedProfileKey) error {
	row := models.ProfileKey{
		ProfileID:          profileID,
		PublicKey:          issued.PublicKey,
		PrivateKey:         issued.PrivateKey,
		PublicKeySignature: issued.PublicKeySignature,
		ExpiresAt:          issued.ExpiresAt,
		RefreshedAfter:     issued.RefreshedAfter,
	}

	err := tx.Where("profile_id = ?", profileID).
		Assign(row).
		FirstOrCreate(&models.ProfileKey{ProfileID: profileID}).Error
	if err != nil {
		return fmt.Errorf("failed to persist profile key: %v", err)
	}

	return tx.Model(&models.ProfileKey{}).
		Where("profile_id = ?", profileID).
		Updates(map[string]interface{}{
			"public_key":           issued.PublicKey,
			"private_key":          issued.PrivateKey,
			"public_key_signature": issued.PublicKeySignature,
			"expires_at":           issued.ExpiresAt,
			"refreshed_after":      issued.RefreshedAfter,
		}).Error
}

func (ps *ProfileKeyService) BuildResponse(issued *IssuedProfileKey) ProfileKeyResponse {
	var resp ProfileKeyResponse
	resp.KeyPair.PrivateKey = issued.PrivateKey
	resp.KeyPair.PublicKey = issued.PublicKey
	resp.PublicKeySignature = issued.PublicKeySignature
	resp.PublicKeySignatureV2 = issued.PublicKeySignature
	resp.ExpiresAt = issued.ExpiresAt.UTC().Format(time.RFC3339)
	resp.RefreshedAfter = issued.RefreshedAfter.UTC().Format(time.RFC3339)
	return resp
}

func (ps *ProfileKeyService) BuildPublicKeysResponse() PublicKeysResponse {
	resp := PublicKeysResponse{
		PlayerCertificateKeys: []PublicKeyEntry{},
		ProfilePropertyKeys:   []PublicKeyEntry{},
		AuthenticationKeys:    []PublicKeyEntry{},
	}

	pubPEM := config.AppConfig.Yggdrasil.Server.SignaturePublicKey
	if pubPEM == "" {
		return resp
	}

	block, _ := pem.Decode([]byte(pubPEM))
	if block == nil {
		return resp
	}

	pub, err := x509.ParsePKCS1PublicKey(block.Bytes)
	if err != nil {
		log.Printf("[profile-key] publickeys parse error: %v", err)
		return resp
	}

	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		log.Printf("[profile-key] publickeys marshal error: %v", err)
		return resp
	}

	entry := PublicKeyEntry{PublicKey: base64.StdEncoding.EncodeToString(der)}
	resp.ProfilePropertyKeys = append(resp.ProfilePropertyKeys, entry)
	resp.PlayerCertificateKeys = append(resp.PlayerCertificateKeys, entry)
	resp.AuthenticationKeys = append(resp.AuthenticationKeys, entry)
	return resp
}
