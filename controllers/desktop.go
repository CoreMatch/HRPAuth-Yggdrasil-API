package controllers

import (
	"errors"
	"net/http"
	"regexp"

	"github.com/gin-gonic/gin"
	"github.com/lnb/HRPAuth-Yggdrasil-API/services"
)

var desktopID = regexp.MustCompile("^[a-f0-9]{32}$")

func (pc *PlayerController) DesktopExchange(c *gin.Context) {
	var req struct {
		Profile string `json:"profile_id"`
		Client  string `json:"client_token"`
	}
	if c.ShouldBindJSON(&req) != nil || !desktopID.MatchString(req.Profile) || !desktopID.MatchString(req.Client) {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "Invalid selection")
		return
	}
	session, err := pc.playerSvc.DesktopExchange(extractBearer(c), req.Profile, req.Client)
	if errors.Is(err, services.ErrCoreTokenInvalid) {
		respondError(c, http.StatusUnauthorized, CodeOAuthLoginRequired, "Desktop authorization required")
		return
	}
	if err != nil {
		respondError(c, http.StatusForbidden, CodeProfileAccessDenied, "Profile unavailable")
		return
	}
	c.Header("Cache-Control", "no-store")
	respondOK(c, "Minecraft session issued", session)
}
