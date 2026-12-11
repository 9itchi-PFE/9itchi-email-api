package router

import (
	"9itchi-email-api/core"
	"9itchi-email-api/handlers"
	"9itchi-email-api/services"

	"github.com/gin-gonic/gin"
)

func InitializeRouter(services *services.Services) *gin.Engine {
	r := gin.New()
	r.Use(gin.Recovery())

	initializeMiddlewares(r)
	initializeRoutes(r, services)

	return r
}

func initializeRoutes(r *gin.Engine, services *services.Services) {
	// Health endpoints
	r.GET("/", handlers.GetHealth)
	r.GET("/health", handlers.GetHealth)

	// public endpoints
	{
		r.GET("/gmail/callback", handlers.GmailCallback(services.Gmail))
		r.GET("/outlook/callback", handlers.OutlookCallback(services.Gmail))
	}

	// user endpoints
	userGroup := r.Group("/")
	userGroup.Use(AuthMiddleware())
	// app sections: an action answers 402 when every quota key it lists is 0 in the student's plan; reads (GET) stay
	// open so that a closed section is still shown, except GET /gmail/connect which starts the Gmail connection
	access := newAccessCache(quotaSource(services))
	// shared by applying and outreach: Gmail and the outgoing emails (outreach composer, scheduled list)
	either := requireAccess(access, core.QuotaAppApplications, core.QuotaAppOutreach)
	eitherGroup := userGroup.Group("/", forActions(either))
	{
		eitherGroup.GET("/gmail/connect", either, handlers.ConnectGmail(services.Gmail))
		eitherGroup.GET("/gmail/status", handlers.GmailStatus(services.Gmail))
		eitherGroup.DELETE("/gmail/connection", handlers.RevokeGmail(services.Gmail))
		eitherGroup.POST("/emails", handlers.SendEmail(services.Email))
		eitherGroup.POST("/emails/schedule", handlers.ScheduleEmail(services.Email))
		eitherGroup.GET("/emails", handlers.ListEmails(services.Email))
		eitherGroup.GET("/emails/attachment-names", handlers.AttachmentNames(services.Email))
		eitherGroup.GET("/emails/:id", handlers.GetEmail(services.Email))
		eitherGroup.PATCH("/emails/:id", handlers.UpdateEmail(services.Email))
		eitherGroup.DELETE("/emails/:id", handlers.CancelEmail(services.Email))
	}
	applicationsGroup := userGroup.Group("/", forActions(requireAccess(access, core.QuotaAppApplications)))
	{
		applicationsGroup.POST("/emails/draft", handlers.DraftEmail(services.Email))
		applicationsGroup.POST("/applications", handlers.Apply(services.Application))
		applicationsGroup.GET("/applications", handlers.ListApplications(services.Application))
		applicationsGroup.GET("/applications/allowance", handlers.Allowance(services.Email))
		applicationsGroup.POST("/applications/match", handlers.Match(services.Match))
		applicationsGroup.GET("/applications/match", handlers.FindMatch(services.Match))
		applicationsGroup.POST("/applications/scores", handlers.Score(services.Score))
		applicationsGroup.GET("/applications/scores", handlers.FindScores(services.Score))
		applicationsGroup.PATCH("/applications/:id", handlers.UpdateApplication(services.Application))
		applicationsGroup.POST("/applications/:id/send", handlers.SendApplicationNow(services.Application))
		applicationsGroup.POST("/applications/:id/follow-up/draft", handlers.DraftFollowUp(services.Application))
		applicationsGroup.POST("/applications/:id/follow-up", handlers.FollowUp(services.Application))
	}
	outreachGroup := userGroup.Group("/", forActions(requireAccess(access, core.QuotaAppOutreach)))
	{
		outreachGroup.POST("/emails/draft-from-link", handlers.DraftFromLink(services.Email))
		outreachGroup.POST("/recruiters/search", handlers.SearchRecruiters(services.Recruiter))
		outreachGroup.POST("/recruiters/company", handlers.CompanyRecruiters(services.Recruiter))
		outreachGroup.GET("/recruiters", handlers.ListRecruiters(services.Recruiter))
		outreachGroup.GET("/recruiters/allowance", handlers.RecruiterAllowance(services.Recruiter))
		outreachGroup.POST("/recruiters/:id/draft", handlers.DraftForRecruiter(services.Email))
	}

	// admin endpoints
	adminGroup := r.Group("/")
	adminGroup.Use(AuthMiddleware(), RequireRole("admin"))
	{
		adminGroup.GET("/admin/users/:id/applications", handlers.UserApplications(services.Application))
		adminGroup.GET("/admin/users/:id/gmail", handlers.UserGmailStatus(services.Gmail))
		adminGroup.GET("/admin/users/:id/sent-with-cv", handlers.UserBuiltSends(services.Email))
		adminGroup.GET("/admin/users/:id/usage", handlers.UserUsage(services.Usage))
		adminGroup.GET("/admin/prospects/stats", handlers.ProspectStats(services.PoolStats))
	}

	// internal endpoints
	internalGroup := r.Group("/")
	internalGroup.Use(InternalAPIKeyMiddleware())
	{
		internalGroup.DELETE("/internal/users/:id", handlers.EraseUser(services.Erase))
		internalGroup.POST("/internal/emails/:id/dispatch", handlers.DispatchScheduled(services.Email))
		internalGroup.GET("/internal/emails/:id/context", handlers.EmailContext(services.Application))
	}

	// Fallback
	r.NoRoute(handlers.NoRoute)
}

// quotaSource is the payments-api client, or nil when none is wired (no section closed).
func quotaSource(s *services.Services) core.QuotaSource {
	if s == nil || s.Clients == nil || s.Clients.Payments == nil {
		return nil
	}
	return s.Clients.Payments
}
