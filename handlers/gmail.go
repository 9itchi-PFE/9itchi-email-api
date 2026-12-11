package handlers

import (
	"net/http"

	"9itchi-email-api/core"
	"9itchi-email-api/models"
	"9itchi-email-api/services"

	"github.com/gin-gonic/gin"
)

// ConnectGmail: GET /gmail/connect?provider=google|microsoft (user) start the OAuth2 of Gmail (default) or Outlook
// (send-only scopes).
func ConnectGmail(svc services.GmailService) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, apiErr := svc.Connect(c.Request.Context(), c.GetString("user_id"), c.Query("provider"))
		if apiErr != nil {
			models.FormatError(c, apiErr)
			return
		}
		c.JSON(http.StatusOK, result)
	}
}

// GmailCallback: GET /gmail/callback (public) finish OAuth2, store AES-GCM encrypted token.
func GmailCallback(svc services.GmailService) gin.HandlerFunc {
	return func(c *gin.Context) {
		redirect, apiErr := svc.GmailCallback(c.Request.Context(), c.Query("code"), c.Query("state"), c.Query("error"))
		if apiErr != nil {
			models.FormatError(c, apiErr)
			return
		}
		c.Redirect(http.StatusFound, redirect)
	}
}

// OutlookCallback: GET /outlook/callback (public) finish Microsoft OAuth2, store AES-GCM encrypted token.
func OutlookCallback(svc services.GmailService) gin.HandlerFunc {
	return func(c *gin.Context) {
		redirect, apiErr := svc.Callback(c.Request.Context(), core.ProviderMicrosoft, c.Query("code"), c.Query("state"), c.Query("error"))
		if apiErr != nil {
			models.FormatError(c, apiErr)
			return
		}
		c.Redirect(http.StatusFound, redirect)
	}
}

// GmailStatus: GET /gmail/status (user) connection state.
func GmailStatus(svc services.GmailService) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, apiErr := svc.GmailStatus(c.Request.Context(), c.GetString("user_id"))
		if apiErr != nil {
			models.FormatError(c, apiErr)
			return
		}
		c.JSON(http.StatusOK, result)
	}
}

// RevokeGmail: DELETE /gmail/connection (user) revoke access and delete token.
func RevokeGmail(svc services.GmailService) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, apiErr := svc.RevokeGmail(c.Request.Context(), c.GetString("user_id"))
		if apiErr != nil {
			models.FormatError(c, apiErr)
			return
		}
		c.JSON(http.StatusOK, result)
	}
}

// UserGmailStatus: GET /admin/users/:id/gmail (admin) whether one student connected Gmail.
func UserGmailStatus(svc services.GmailService) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, apiErr := svc.UserGmailStatus(c.Request.Context(), c.Param("id"))
		if apiErr != nil {
			models.FormatError(c, apiErr)
			return
		}
		c.JSON(http.StatusOK, result)
	}
}
