package main

import (
	"embed"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lnb/HRPAuth-Yggdrasil-API/clients"
	"github.com/lnb/HRPAuth-Yggdrasil-API/config"
	"github.com/lnb/HRPAuth-Yggdrasil-API/controllers"
	"github.com/lnb/HRPAuth-Yggdrasil-API/database"
	"github.com/lnb/HRPAuth-Yggdrasil-API/redis"
	"github.com/lnb/HRPAuth-Yggdrasil-API/services"
)

//go:embed sdk/*
var sdkFS embed.FS

func CORSMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		origin := config.AppConfig.Server.CORSOrigin
		if origin == "" {
			origin = strings.TrimRight(config.AppConfig.Runtime.FrontendURL, "/")
		} else if origin == "*" {
			reqOrigin := c.Request.Header.Get("Origin")
			if reqOrigin != "" {
				origin = reqOrigin
			}
		}

		c.Writer.Header().Set("Access-Control-Allow-Origin", origin)
		c.Writer.Header().Set("Access-Control-Allow-Credentials", "true")
		c.Writer.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		c.Writer.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")

		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}

		c.Next()
	}
}

// statusRecorder 捕获响应状态码，供访问日志使用。
type statusRecorder struct {
	gin.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Write(b []byte) (int, error) {
	if sr.status == 0 {
		sr.status = http.StatusOK
	}
	return sr.ResponseWriter.Write(b)
}

// AccessLogMiddleware 输出统一前缀 [YGG-HTTP] 的全局访问日志。
// 需要配合 controllers.RequestIDMiddleware 使用（先注册），仅记录请求元信息，
// 不读取请求体，避免日志中出现密码或凭据。
func AccessLogMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: c.Writer}
		c.Writer = rec

		c.Next()

		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		log.Printf("[YGG-HTTP] request_id=%s method=%s path=%s query=%s client_ip=%s status=%d duration_ms=%d",
			c.GetString("request_id"), c.Request.Method, c.Request.URL.Path, c.Request.URL.RawQuery, c.ClientIP(), status, time.Since(start).Milliseconds())
	}
}

func main() {
	// Initialize configuration (creates default if missing)
	startupCtrl := controllers.NewStartupController()
	if err := startupCtrl.InitializeConfig(); err != nil {
		log.Fatalf("Failed to initialize config: %v", err)
	}

	config.Load()
	if id, secret := os.Getenv("YGG_CLIENT_ID"), os.Getenv("YGG_CLIENT_SECRET"); id != "" || secret != "" {
		if id == "" || secret == "" {
			log.Fatal("YGG_CLIENT_ID and YGG_CLIENT_SECRET must be supplied together")
		}
		config.AppConfig.CoreAPI.ClientID, config.AppConfig.CoreAPI.ClientSecret = id, secret
	}

	// Resolve credentials before constructing clients that call Armorial.
	resolveCoreCredentials()

	database.Init()

	// Initial migrations for Yggdrasil-specific tables
	if err := startupCtrl.EnsureMigrations(); err != nil {
		log.Fatalf("Failed to ensure database migrations: %v", err)
	}

	// Fetch metadata from Core before starting server
	if err := startupCtrl.FetchMetadata(); err != nil {
		log.Printf("Warning: Failed to fetch metadata from Core at startup: %v. CORS and some metadata may be incorrect until successfully fetched.", err)
	}

	redis.Init()
	migrationStore, err := services.NewRedisMigrationStore(redis.Client, services.MigrationStoreOptions{})
	if err != nil {
		log.Fatalf("Failed to initialize migration store: %v", err)
	}
	migrationResultStore, err := services.NewRedisMigrationResultStore(redis.Client, 0)
	if err != nil {
		log.Fatalf("Failed to initialize migration result store: %v", err)
	}
	migrationCoordinator, err := services.NewMigrationCoordinator(
		clients.NewCoreClient(),
		migrationStore,
		migrationResultStore,
		services.NewAuthService(),
		services.NewTextureMigrationVerifier(services.NewTextureService()),
		database.DB,
	)
	if err != nil {
		log.Fatalf("Failed to initialize migration coordinator: %v", err)
	}

	// Background cleanup tasks
	tokenCleanupCtrl := controllers.NewTokenCleanupController()
	tokenCleanupCtrl.Start(1 * time.Hour)

	sessionCleanupCtrl := controllers.NewSessionCleanupController()
	sessionCleanupCtrl.Start(24 * time.Hour)

	botCleanupCtrl := controllers.NewBotUserCleanupController()
	botCleanupCtrl.Start(24 * time.Hour)

	mbeTimeoutCtrl := controllers.NewMBETimeoutCleanupController()
	mbeTimeoutCtrl.Start(30 * time.Second)
	mbeTimeoutCtrl.LogStarted()

	go func() {
		textureService := services.NewTextureService()
		services.PurgeDeletedProfiles()
		textureService.CleanupOrphanedTextures()
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			services.PurgeDeletedProfiles()
			textureService.CleanupOrphanedTextures()
		}
	}()

	r := gin.Default()

	r.Use(controllers.RequestIDMiddleware())
	r.Use(CORSMiddleware())
	r.Use(AccessLogMiddleware())

	yggdrasilCtrl := controllers.NewYggdrasilController()
	registerCtrl := controllers.NewRegisterController()
	internalCtrl := controllers.NewInternalController()
	migrationCtrl := controllers.NewMigrationController(clients.NewCoreClient(), migrationCoordinator)
	migrationStatusCtrl := controllers.NewMigrationStatusController(clients.NewCoreClient(), migrationCoordinator)
	migrationRollbackCtrl := controllers.NewMigrationRollbackController(clients.NewCoreClient(), migrationCoordinator)
	playerCtrl := controllers.NewPlayerController()
	adminCtrl := controllers.NewAdminController()
	microsoftCtrl := controllers.NewMicrosoftController()

	r.GET("/", yggdrasilCtrl.Meta)
	// 专用存活探针：不查数据库、不做重活，供容器 healthcheck 使用。
	// 契约：MC-Contract docs/api/openapi/hrpauth-yggdrasil-business.yaml `/health`。
	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "ok",
			"data":    gin.H{"status": "ok"},
			"meta":    gin.H{"request_id": c.GetString("request_id")},
		})
	})
	r.POST("/register", registerCtrl.Register)
	r.POST("/internal/proxy-register", internalCtrl.ProxyRegister)
	r.POST("/internal/migrations/commit", migrationCtrl.Commit)
	r.POST("/internal/migrations/:migration_id/reconcile", migrationStatusCtrl.Reconcile)
	r.POST("/internal/migrations/:migration_id/rollback", migrationRollbackCtrl.Rollback)
	r.GET("/internal/heartbeat", internalCtrl.Heartbeat)

	admin := r.Group("/admin")
	{
		admin.POST("/claim-user", adminCtrl.ClaimUser)
		admin.POST("/force-bind", adminCtrl.ForceBind)
		admin.GET("/default-profile/:uuid", adminCtrl.DefaultProfile)
		admin.GET("/profile-owner/:profile_uuid", adminCtrl.ProfileOwner)
	}

	player := r.Group("/player")
	{
		player.GET("", playerCtrl.Info)
		player.GET("/profile", playerCtrl.GetGameProfile)
		player.POST("/profile", playerCtrl.CreateGameProfile)
		player.POST("/profile/set-default", playerCtrl.SetDefaultProfile)
		player.GET("/profiles", playerCtrl.ListProfiles)
		player.POST("/session/exchange", playerCtrl.DesktopExchange)
		player.DELETE("/profiles/:profile_id", playerCtrl.ScheduleProfileDeletion)
		player.POST("/profiles/:profile_id/restore", playerCtrl.RestoreProfile)
		player.POST("/mojang-bind-enable", playerCtrl.EnableMojangBind)
		player.POST("/mojang-bind-disable", playerCtrl.DisableMojangBind)
		player.POST("/skin-sync-enable", playerCtrl.EnableSkinSync)
		player.POST("/skin-sync-disable", playerCtrl.DisableSkinSync)
		player.POST("/microsoft-bind", microsoftCtrl.Bind)
		player.POST("/microsoft-unbind", microsoftCtrl.Unbind)
	}

	r.GET("/mojang/profile/:uuid", playerCtrl.Profile)
	r.GET("/texture/mojang/:uuid", playerCtrl.Texture)

	auth := r.Group("/authserver")
	{
		auth.POST("/authenticate", yggdrasilCtrl.Authenticate)
		auth.POST("/microsoft", microsoftCtrl.Exchange)
		auth.POST("/refresh", yggdrasilCtrl.Refresh)
		auth.POST("/validate", yggdrasilCtrl.Validate)
		auth.POST("/invalidate", yggdrasilCtrl.Invalidate)
		auth.POST("/signout", yggdrasilCtrl.Signout)
	}

	session := r.Group("/sessionserver/session/minecraft")
	{
		session.POST("/join", yggdrasilCtrl.Join)
		session.GET("/hasJoined", yggdrasilCtrl.HasJoined)
		session.GET("/hasjoined", yggdrasilCtrl.HasJoined)
		session.GET("/profile/:uuid", yggdrasilCtrl.ProfileQuery)
	}

	api := r.Group("/api")
	{
		api.POST("/profiles/minecraft", yggdrasilCtrl.BatchProfiles)
		// Texture upload/delete might be delegated to asset service later
	}

	r.GET("/textures/:hash", yggdrasilCtrl.DownloadTexture)
	r.GET("/previews/:fileName", yggdrasilCtrl.DownloadPreview)
	r.GET("/texture/avatar/:uuid", yggdrasilCtrl.DownloadSkinAvatar)
	r.POST("/texture/get", yggdrasilCtrl.GetTextures)
	r.POST("/texture/upload/:uuid", yggdrasilCtrl.UploadTexture)
	r.DELETE("/texture/delete/:uuid/:type", yggdrasilCtrl.DeleteTexture)
	r.GET("/skin/:username", yggdrasilCtrl.LegacySkin)
	r.GET("/skins/MinecraftSkins/:username", yggdrasilCtrl.LegacySkin)

	minecraftServices := r.Group("/minecraftservices")
	{
		minecraftServices.POST("/player/certificates", yggdrasilCtrl.PlayerCertificates)
		minecraftServices.GET("/publickeys", yggdrasilCtrl.PublicKeys)
	}

	r.NoRoute(func(c *gin.Context) {
		c.JSON(http.StatusNotFound, gin.H{
			"error":        "Not Found",
			"errorMessage": "The requested endpoint does not exist.",
			"cause":        nil,
		})
	})

	// Register with Armorial core in background
	go func() {
		time.Sleep(2 * time.Second) // Wait for server to start
		if err := startupCtrl.RegisterService(); err != nil {
			log.Printf("Warning: Microservice registration failed: %v", err)
		}
		// Upload SDK package (imitating haskinproxy success)
		startupCtrl.UploadSDKPackage(sdkFS)
	}()

	log.Printf("Armorial Yggdrasil API Provider listening on %s", config.AppConfig.Server.Port)
	r.Run(config.AppConfig.Server.Port)
}

// resolveCoreCredentials exchanges bootstrap credentials before runtime use.
func resolveCoreCredentials() {
	core := &config.AppConfig.CoreAPI
	if core.ClientID == "" || core.ClientSecret == "" {
		return // client not configured; core calls stay disabled as before
	}
	serviceName := config.AppConfig.Microservice.Name
	if serviceName == "" {
		log.Fatalf("credential resolution requires a stable microservice.name")
	}
	baseURL := strings.TrimRight(core.BaseURL, "/")
	superID, superSecret := core.ClientID, core.ClientSecret

	res, err := clients.ResolveServiceCredentials(baseURL, serviceName, superID, superSecret, nil,
		"ops.token.verify", "ops.credentials.verify", "ops.users.read", "ops.users.claim",
		"ops.migrations.read", "ops.migrations.rollback", "ops.presence.key", "ops.sdk.write")
	if err != nil {
		log.Fatalf("credential resolution failed (refusing to start with unverified or super credentials): %v", err)
	}
	if res.Exchanged {
		log.Printf("credentials: super client detected and exchanged for per-service client %q; super credentials discarded from memory", res.ClientID)
		core.ClientID, core.ClientSecret = res.ClientID, res.ClientSecret
		applyResolvedCredentialsToConfigFile(superID, superSecret, res)
	} else {
		log.Printf("credentials: configured client %q confirmed as per-service client (no exchange needed)", core.ClientID)
	}
}

// applyResolvedCredentialsToConfigFile only changes a matching local YAML pair.
func applyResolvedCredentialsToConfigFile(superID, superSecret string, res *clients.Resolution) {
	if config.IsRenderedDeployment() || os.Getenv("YGG_CLIENT_SECRET") != "" {
		log.Printf("credentials: replace the deployment bootstrap input with the dedicated %q credential before restarting", res.ClientID)
		return
	}
	configPath := filepath.Join(config.ConfigFileDir, config.ConfigFileName)
	n, err := config.RewriteClientCredentials(configPath, superID, superSecret, res.ClientID, res.ClientSecret, []string{"core_api"})
	if err != nil {
		log.Printf("ERROR: config file could not be rewritten with the per-service credentials (the service keeps running with the in-memory credentials): %v; inject the dedicated credential before restarting", err)
		return
	}
	log.Printf("credentials: config file rewritten with per-service client %q (sections replaced=%d, previous content kept at %s.bak)", res.ClientID, n, configPath)
}
