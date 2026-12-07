package api

import (
	"net/http"

	"berthport/internal/configsync"
	"github.com/gin-gonic/gin"
)

func syncResponse[T any](c *gin.Context, v T, err error) {
	if err != nil {
		Fail(c, http.StatusBadRequest, CodeBadRequest, err.Error())
		return
	}
	OK(c, v)
}
func (s *Server) registerSync(r *gin.RouterGroup) {
	g := r.Group("/sync")
	g.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		if c.Request.Method != "GET" && c.ContentType() != "application/json" {
			Fail(c, http.StatusUnsupportedMediaType, CodeBadRequest, "需要 JSON 请求")
			return
		}
		c.Next()
	})
	engine := s.svc.Sync
	g.GET("", func(c *gin.Context) { v, e := engine.Info(); syncResponse(c, v, e) })
	config := func(test bool) gin.HandlerFunc {
		return func(c *gin.Context) {
			var p configsync.Config
			if !bind(c, &p) {
				return
			}
			v, e := engine.Configure(c.Request.Context(), p, test)
			syncResponse(c, v, e)
		}
	}
	g.POST("/test", config(true))
	g.PUT("/config", config(false))
	g.POST("/run", func(c *gin.Context) {
		var p configsync.Request
		if !bind(c, &p) {
			return
		}
		v, e := engine.Run(c.Request.Context(), p)
		syncResponse(c, v, e)
	})
	g.GET("/history", func(c *gin.Context) {
		v, e := engine.History(c.Request.Context(), c.Query("local") == "true")
		syncResponse(c, v, e)
	})
	g.POST("/backup", func(c *gin.Context) { v, e := engine.Backup(c.Request.Context()); syncResponse(c, v, e) })
	g.DELETE("/history/:id", func(c *gin.Context) {
		e := engine.DeleteBackup(c.Request.Context(), c.Param("id"))
		syncResponse(c, true, e)
	})
}
