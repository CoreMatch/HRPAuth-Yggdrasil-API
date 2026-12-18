package services

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lnb/HRPAuth-Yggdrasil-API/config"
	"github.com/lnb/HRPAuth-Yggdrasil-API/database"
	"github.com/lnb/HRPAuth-Yggdrasil-API/models"
)

func TestDesktopSessionRevocation(t *testing.T) {
	setupPlayerTestDB(t)
	if err := database.DB.AutoMigrate(&models.Session{}); err != nil {
		t.Fatal(err)
	}
	conf := config.AppConfig
	local := *conf
	local.Yggdrasil.Security.TokenExpiryDays = 1
	local.Yggdrasil.Security.SessionExpirySeconds = 30
	config.AppConfig = &local
	t.Cleanup(func() { config.AppConfig = conf })
	var revoked atomic.Bool
	owner := strings.Repeat("a", 32)
	family := strings.Repeat("b", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/verify-token" {
			fmt.Fprintf(w, `{"success":true,"data":{"uuid":%q,"client_id":"samuel-desktop","resource":"https://ha.mcnb.dev","family_id":%q,"scopes":["minecraft.profiles","minecraft.launch"],"is_service":false}}`, owner, family)
			return
		}
		if r.URL.Path != "/internal/oauth/desktop/status" {
			t.Error("unexpected route")
		}
		fmt.Fprintf(w, `{"success":true,"data":{"active":%t}}`, !revoked.Load())
	}))
	defer server.Close()
	ps := NewPlayerService()
	ps.coreClient.BaseURL = server.URL
	ps.coreClient.HTTPClient = server.Client()
	ps.authSvc.coreClient = ps.coreClient
	id, _ := seedPlayerAccountWithToken(t, "Alex", "")
	if err := database.DB.Model(&models.Account{}).Where("id=?", id).Update("core_user_id", owner).Error; err != nil {
		t.Fatal(err)
	}
	if got, ok := ps.authSvc.TextureAccount("sc1_test"); !ok || got != id {
		t.Fatal("missing texture owner")
	}
	profiles, err := ps.ListProfiles("sc1_test")
	if err != nil || len(profiles) != 1 {
		t.Fatal(err)
	}
	if _, err = ps.DesktopExchange("sc1_test", "other", "client"); err == nil {
		t.Fatal("accepted foreign profile")
	}
	session, err := ps.DesktopExchange("sc1_test", profiles[0].ID, "client")
	if err != nil {
		t.Fatal(err)
	}
	auth := ps.authSvc
	if auth.ValidateTokenForRefresh(session.Access, "client") != nil || auth.ValidateToken(session.Access, "") != nil {
		t.Fatal("unscoped native token")
	}
	if _, ok := auth.TextureAccount(session.Access); ok {
		t.Fatal("game token managed textures")
	}
	token := auth.ValidateGameToken(session.Access, "")
	if token == nil || token.DesktopFamily == nil || !auth.CreateBoundSession(token.SelectedProfileID, "server", "", token.DesktopFamily) {
		t.Fatal("game session failed")
	}
	if auth.GetSessionByProfileAndServer("Alex", "server") == nil {
		t.Fatal("missing join")
	}
	revoked.Store(true)
	if auth.ValidateGameToken(session.Access, "") != nil || auth.GetSessionByProfileAndServer("Alex", "server") != nil {
		t.Fatal("authorization survived revocation")
	}
}
