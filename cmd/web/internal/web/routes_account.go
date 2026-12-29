package web

import (
	authhandlers "thirdcoast.systems/rewind/cmd/web/handlers/auth"
	settingspage "thirdcoast.systems/rewind/cmd/web/handlers/settings"
)

func (s *Webserver) registerExtensionRoutes() {
	extensionAPIGroup := s.Group("/api/extension")
	extensionAPIGroup.Use(s.extensionCORSMiddleware)
	extensionAPIGroup.GET("/auth/start", s.HandleAPIExtensionAuthStart)
	extensionAPIGroup.GET("/auth/finish", s.HandleAPIExtensionAuthFinish)
	extensionAPIGroup.GET("/status", s.HandleAPIExtensionStatus)
	extensionAPIGroup.GET("/status/stream", s.HandleAPIExtensionStatusStream)
	extensionAPIGroup.POST("/archive", s.HandleAPIExtensionArchive)
	extensionAPIGroup.POST("/marks", s.HandleAPIExtensionMark)
	extensionAPIGroup.POST("/cookies", s.HandleAPIExtensionCookies)
	extensionAPIGroup.POST("/logout", s.HandleAPIExtensionLogout)

	s.GET("/extension/rewind-chrome.zip", s.HandleExtensionChrome)
	s.GET("/extension/rewind-firefox.xpi", s.HandleExtensionFirefox)
}

func (s *Webserver) registerSettingsRoutes() {
	settingsGroup := s.Group("/settings")
	settingsGroup.GET("", settingspage.HandleSettingsPage(s.sessionManager, s.dbc, s.encryptionManager, s.settingsCache))
	settingsGroup.POST("/cookies", settingspage.HandleSettingsCookies(s.sessionManager, s.dbc, s.encryptionManager, s.settingsCache))
	settingsGroup.GET("/cookies/view", settingspage.HandleSettingsViewCookies(s.sessionManager, s.dbc))
	settingsGroup.GET("/cookies/download", settingspage.HandleSettingsDownloadCookies(s.sessionManager, s.dbc, s.encryptionManager))
	settingsGroup.POST("/cookies/delete", settingspage.HandleSettingsDeleteCookies(s.sessionManager, s.dbc, s.encryptionManager, s.settingsCache))
	settingsGroup.POST("/username", settingspage.HandleSettingsUsername(s.sessionManager, s.dbc))
	settingsGroup.POST("/interface", settingspage.HandleSettingsInterface(s.sessionManager, s.dbc, s.encryptionManager, s.settingsCache))
	settingsGroup.POST("/appearance", settingspage.HandleSettingsAppearance(s.sessionManager, s.dbc))
	settingsGroup.GET("/keybindings", settingspage.HandleSettingsKeybindingsPage(s.sessionManager, s.dbc))
	settingsGroup.POST("/tokens", settingspage.HandleCreateToken(s.sessionManager, s.dbc, s.encryptionManager, s.settingsCache))
	settingsGroup.POST("/tokens/:id/revoke", settingspage.HandleRevokeToken(s.sessionManager, s.dbc, s.encryptionManager, s.settingsCache))
	settingsGroup.POST("/webhooks", settingspage.HandleSettingsWebhookCreate(s.sessionManager, s.dbc, s.encryptionManager, s.settingsCache))
	settingsGroup.POST("/webhooks/:id", settingspage.HandleSettingsWebhookUpdate(s.sessionManager, s.dbc, s.encryptionManager, s.settingsCache))
	settingsGroup.POST("/webhooks/:id/active", settingspage.HandleSettingsWebhookActive(s.sessionManager, s.dbc, s.encryptionManager, s.settingsCache))
	settingsGroup.POST("/webhooks/:id/test", settingspage.HandleSettingsWebhookTest(s.sessionManager, s.dbc, s.encryptionManager, s.settingsCache))
	settingsGroup.POST("/webhooks/:id/pause", settingspage.HandleSettingsWebhookPause(s.sessionManager, s.dbc, s.encryptionManager, s.settingsCache))
	settingsGroup.POST("/webhooks/:id/delete", settingspage.HandleSettingsWebhookDelete(s.sessionManager, s.dbc, s.encryptionManager, s.settingsCache))
}

func (s *Webserver) registerAuthRoutes() {
	// Auth routes
	s.GET("/login", authhandlers.HandleLoginPage(s.sessionManager, s.dbc))
	s.POST("/login", authhandlers.HandleLogin(s.sessionManager, s.dbc))
	s.GET("/register", authhandlers.HandleRegisterPage(s.sessionManager, s.dbc, s.settingsCache))
	s.POST("/register", authhandlers.HandleRegister(s.sessionManager, s.dbc, s.settingsCache))
	s.GET("/logout", authhandlers.HandleLogout(s.sessionManager))
}
