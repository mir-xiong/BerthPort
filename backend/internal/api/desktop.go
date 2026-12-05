package api

import "github.com/gin-gonic/gin"

// registerDesktop 桌面端专用接口，仅在桌面端注册
func (s *Server) registerDesktop(r *gin.RouterGroup) {
	r.GET("/desktop", s.desktopInfo)
	r.PUT("/desktop/open-at-login", s.setOpenAtLogin)
	r.POST("/desktop/check-for-updates", s.checkForUpdates)
}

func (s *Server) desktopInfo(c *gin.Context) {
	OK(c, gin.H{"open_at_login": s.desktop.OpenAtLogin(), "can_update": s.desktop.CanUpdate()})
}

func (s *Server) checkForUpdates(c *gin.Context) {
	if err := s.desktop.CheckForUpdates(); err != nil {
		FailErr(c, err)
		return
	}
	OK(c, nil)
}

func (s *Server) setOpenAtLogin(c *gin.Context) {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if !bind(c, &in) {
		return
	}
	if err := s.desktop.SetOpenAtLogin(in.Enabled); err != nil {
		FailErr(c, err)
		return
	}
	s.desktopInfo(c)
}
