package controllers

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/lnb/HRPAuth-Yggdrasil-API/services"
)

func (pc *PlayerController) ListProfiles(c *gin.Context) {
	profiles, err := pc.playerSvc.ListProfiles(extractBearer(c))
	if err != nil {
		respondPlayerActionError(c, err, "list_profiles")
		return
	}
	respondOK(c, "ok", gin.H{"profiles": profiles})
}

func (pc *PlayerController) ScheduleProfileDeletion(c *gin.Context) {
	pc.setProfileDeletion(c, true, "schedule_profile_deletion")
}

func (pc *PlayerController) RestoreProfile(c *gin.Context) {
	pc.setProfileDeletion(c, false, "restore_profile")
}

func (pc *PlayerController) setProfileDeletion(c *gin.Context, deleting bool, action string) {
	profile, err := pc.playerSvc.SetProfileDeletion(extractBearer(c), c.Param("profile_id"), deleting)
	if errors.Is(err, services.ErrProfileDeletionExpired) {
		respondError(c, http.StatusConflict, CodeProfileDeletionExpired, "profile deletion recovery period expired")
		return
	}
	if err != nil {
		respondPlayerActionError(c, err, action)
		return
	}
	respondOK(c, "ok", profile)
}
