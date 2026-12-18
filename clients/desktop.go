package clients

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/lnb/HRPAuth-Yggdrasil-API/models"
)

const desktopResource = "https://ha.mcnb.dev"

func (c *CoreClient) DesktopUser(token, scope string) (*models.User, string, error) {
	if !strings.HasPrefix(token, "sc1_") {
		return nil, "", ErrInvalidCoreResponse
	}
	var resp struct {
		Success bool
		Data    struct {
			models.User
			Service  *bool  `json:"is_service"`
			Client   string `json:"client_id"`
			Resource string
			Scopes   []string
			Family   string `json:"family_id"`
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := c.doRequestContext(ctx, "POST", "/internal/verify-token", map[string]string{"token": token, "resource": desktopResource}, &resp)
	user := resp.Data
	if err != nil || !resp.Success || user.Service == nil || *user.Service || user.Client != "samuel-desktop" || user.Resource != desktopResource || len(user.UUID) != 32 || len(user.Family) != 64 || !slices.Contains(user.Scopes, scope) {
		return nil, "", ErrInvalidCoreResponse
	}
	return &user.User, user.Family, nil
}

func (c *CoreClient) DesktopActive(subject, family string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var resp struct {
		Success bool
		Data    struct{ Active bool }
	}
	err := c.doRequestContext(ctx, "POST", "/internal/oauth/desktop/status", map[string]string{"uuid": subject, "resource": desktopResource, "family_id": family}, &resp)
	return err == nil && resp.Success && resp.Data.Active
}
