package api

import (
	"io/fs"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"berthport/internal/config"
	"berthport/internal/service"
)

// Version 由构建时 -ldflags 注入
var Version = "dev"

type Server struct {
	cfg *config.Config
	db  *gorm.DB
	svc *service.Service
	// desktop 非空表示运行在桌面端
	desktop Desktop
}

// Desktop 桌面端提供的系统集成能力；网页版为 nil
type Desktop interface {
	OpenAtLogin() bool
	SetOpenAtLogin(open bool) error
	CanUpdate() bool
	CheckForUpdates() error
}

// NewRouter 构建路由。webFS 为前端构建产物，为 nil 时不提供前端页面（开发模式由 Vite 提供）；
// desktop 非空时为桌面端：跳过管理员登录，并注册桌面端接口
func NewRouter(cfg *config.Config, db *gorm.DB, svc *service.Service, webFS fs.FS, desktop Desktop) *gin.Engine {
	s := &Server{cfg: cfg, db: db, svc: svc, desktop: desktop}

	// 未显式指定 GIN_MODE 时使用 release，开发时由 Makefile 设置为 debug
	if os.Getenv("GIN_MODE") == "" {
		gin.SetMode(gin.ReleaseMode)
	}
	r := gin.New()
	r.Use(gin.Recovery())
	// 不信任任何代理头，ClientIP 始终取连接的真实地址（防止伪造 X-Forwarded-For 冒充本机）
	_ = r.SetTrustedProxies(nil)

	v1 := r.Group("/api/v1", s.authMiddleware())
	v1.GET("/healthz", s.healthz)
	v1.GET("/system/info", s.systemInfo)
	s.registerAuth(v1)
	s.registerSync(v1)
	s.registerNodes(v1)
	s.registerTagsAndGroups(v1)
	s.registerImportAndSubscriptions(v1)
	s.registerPortsAndCore(v1)
	if desktop != nil {
		s.registerDesktop(v1)
	}

	r.NoRoute(noRoute(webFS))
	return r
}

func (s *Server) healthz(c *gin.Context) {
	sqlDB, err := s.db.DB()
	if err == nil {
		err = sqlDB.PingContext(c.Request.Context())
	}
	if err != nil {
		Fail(c, http.StatusServiceUnavailable, CodeInternal, "database unavailable: "+err.Error())
		return
	}
	OK(c, gin.H{"status": "ok"})
}

func (s *Server) systemInfo(c *gin.Context) {
	OK(c, gin.H{
		"name":     "BerthPort",
		"version":  Version,
		"db_type":  s.cfg.DBType,
		"data_dir": s.cfg.DataDir,
	})
}

// noRoute API 路径返回 JSON 404；其他路径提供前端静态文件，找不到时回退到 index.html 交给前端路由
func noRoute(webFS fs.FS) gin.HandlerFunc {
	var fileServer http.Handler
	if webFS != nil {
		fileServer = http.FileServer(http.FS(webFS))
	}
	return func(c *gin.Context) {
		if webFS == nil || strings.HasPrefix(c.Request.URL.Path, "/api/") {
			Fail(c, http.StatusNotFound, CodeNotFound, "not found")
			return
		}
		path := strings.TrimPrefix(c.Request.URL.Path, "/")
		if path != "" {
			if _, err := fs.Stat(webFS, path); err == nil {
				fileServer.ServeHTTP(c.Writer, c.Request)
				return
			}
		}
		c.FileFromFS("/", http.FS(webFS))
	}
}
