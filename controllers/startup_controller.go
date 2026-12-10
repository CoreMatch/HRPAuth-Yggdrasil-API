package controllers

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	_ "github.com/go-sql-driver/mysql"
	"github.com/golang-migrate/migrate/v4"
	mysqldriver "github.com/golang-migrate/migrate/v4/database/mysql"
	"github.com/golang-migrate/migrate/v4/source"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/lnb/HRPAuth-Yggdrasil-API/clients"
	"github.com/lnb/HRPAuth-Yggdrasil-API/config"
	"github.com/lnb/HRPAuth-Yggdrasil-API/database/migrations"
	"github.com/lnb/HRPAuth-Yggdrasil-API/utils"

	"gopkg.in/yaml.v3"
)

type StartupController struct{}

const ConfigFileName = "config.yaml"

func NewStartupController() *StartupController {
	return &StartupController{}
}

func (sc *StartupController) InitializeConfig() error {
	configPath := filepath.Join(config.ConfigFileDir, config.ConfigFileName)
	log.Printf("Initializing configuration. Looking for config at: %s", configPath)

	// Check if config file exists
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		log.Printf("Config file not found at %s, creating default config...", configPath)
		return sc.createDefaultConfig(configPath)
	}

	log.Printf("Config file found at %s", configPath)

	// Check config file version and migrate if necessary
	if err := sc.checkAndMigrateConfig(configPath); err != nil {
		return fmt.Errorf("failed to check/migrate config: %v", err)
	}

	return nil
}

func (sc *StartupController) buildDefaultConfig(publicKeyPath, privateKeyPath string) map[string]interface{} {
	return map[string]interface{}{
		"version": config.ConfigVersion,
		"site": map[string]interface{}{
			"name":           "Armorial",
			"implementation": "Armorial Yggdrasil API Provider",
			"version":        "1.3.0",
		},
		"server": map[string]interface{}{
			"port":        ":2770",
			"cors_origin": "",
		},
		"callback": map[string]interface{}{
			"url": "http://localhost:2770",
		},
		"microservice": map[string]interface{}{
			"name":              "HRPAuth-Yggdrasil-API",
			"ttl_seconds":       120,
			"relay_url":         "http://localhost:2770",
			"relay_path_prefix": config.DefaultRelayPathPrefix,
			"profile_cards": map[string]interface{}{
				"Minecraft Assets": 200,
				"Mojang Binding":   100,
			},
		},
		"database": map[string]interface{}{
			"host":         "127.0.0.1",
			"db_name":      "hrpa",
			"user":         "hrpa",
			"password":     "hrpa",
			"charset":      "utf8mb4",
			"table_prefix": "haygg_",
		},
		"redis": map[string]interface{}{
			"host":     "127.0.0.1",
			"port":     6379,
			"password": "",
			"db":       0,
			"prefix":   "hrpauth_ygg_",
		},
		"core_api": map[string]interface{}{
			"base_url":      "http://localhost:2778",
			"client_id":     "",
			"client_secret": "",
		},
		"security": map[string]interface{}{
			"rate_limit_max_attempts": 10,
			"rate_limit_window_sec":   600,
		},
		"yggdrasil": map[string]interface{}{
			"server": map[string]interface{}{
				"name":                       "Armorial",
				"implementation":             "Armorial Yggdrasil API Provider",
				"version":                    "1.3.0",
				"signature_public_key_path":  publicKeyPath,
				"signature_private_key_path": privateKeyPath,
				"textures_storage":           "./storage",
				"links": map[string]interface{}{
					"homepage": "",
					"register": "",
				},
				"skin_domains": []string{},
			},
			"security": map[string]interface{}{
				"token_expiry_days":      15,
				"session_expiry_seconds": 28800,
				"max_texture_width":      1024,
				"max_texture_height":     1024,
				"max_texture_file_size":  config.DefaultMaxTextureFileSize,
				"max_tokens_per_user":    10,
			},
			"limits": map[string]interface{}{
				"max_profiles_per_account": config.DefaultMaxProfilesPerAccount,
			},
			"feature_flags": map[string]interface{}{
				"non_email_login":             true,
				"legacy_skin_api":             true,
				"no_mojang_namespace":         false,
				"enable_mojang_anti_features": false,
				"enable_profile_key":          false,
				"username_check":              true,
				"enable_ip_check":             false,
			},
		},
	}
}

func (sc *StartupController) createDefaultConfig(path string) error {
	cfgDir := filepath.Dir(path)

	publicKeyPath := filepath.Join(cfgDir, "public_key.pem")
	privateKeyPath := filepath.Join(cfgDir, "private_key.pem")

	if err := sc.generateKeyPair(publicKeyPath, privateKeyPath); err != nil {
		log.Printf("Warning: Failed to generate RSA key pair: %v", err)
		log.Printf("Falling back to pseudo-random keys...")
		if err := sc.generatePseudoKeys(publicKeyPath, privateKeyPath); err != nil {
			log.Printf("Warning: Failed to generate pseudo keys: %v", err)
		}
	}

	defaultConfig := sc.buildDefaultConfig(publicKeyPath, privateKeyPath)

	data, err := yaml.Marshal(defaultConfig)
	if err != nil {
		return fmt.Errorf("failed to marshal default config: %v", err)
	}

	if err := os.WriteFile(path, data, 0644); err != nil {
		return fmt.Errorf("failed to write config file: %v", err)
	}

	log.Printf("Default config file created at %s", path)
	log.Printf("Key pair generated at %s and %s", publicKeyPath, privateKeyPath)
	log.Printf("Please edit the configuration file and restart the application")
	return nil
}

// checkAndMigrateConfig checks the config file's version and upgrades it step
// by step (chain migration, see config.MigrateConfig). The original file is
// backed up before any migration and is left untouched on failure.
func (sc *StartupController) checkAndMigrateConfig(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("failed to read config file: %v", err)
	}

	var currentConfig map[string]interface{}
	if err := yaml.Unmarshal(data, &currentConfig); err != nil {
		return fmt.Errorf("failed to parse config file: %v", err)
	}

	currentVersion, _ := currentConfig["version"].(string)
	if currentVersion == config.ConfigVersion {
		log.Printf("Config file version %s is up-to-date", currentVersion)
		return nil
	}

	// A config file newer than the program supports must not be rewritten:
	// an older program cannot safely migrate a newer schema.
	if config.VersionMajor(currentVersion) > config.VersionMajor(config.ConfigVersion) {
		log.Printf("Warning: config file version %q is newer than supported version %q, continuing without migration",
			currentVersion, config.ConfigVersion)
		return nil
	}

	log.Printf("Config file version %q is older than %q, migrating...", currentVersion, config.ConfigVersion)

	// Backup the original file before any migration.
	if err := config.BackupConfigFile(path, currentVersion); err != nil {
		return fmt.Errorf("failed to backup config file: %v", err)
	}

	migrated, changed, err := config.MigrateConfig(currentConfig, func() string { return utils.GenerateRandomToken(32) })
	if err != nil {
		return fmt.Errorf("failed to migrate config: %v", err)
	}
	if !changed {
		return nil
	}

	// Preserve existing key paths if present; otherwise generate a new key pair
	// and record the paths in the migrated config.
	cfgDir := filepath.Dir(path)
	publicKeyPath := filepath.Join(cfgDir, "public_key.pem")
	privateKeyPath := filepath.Join(cfgDir, "private_key.pem")

	existingPubPath, existingPrivPath := sc.getExistingKeyPaths(migrated)
	if existingPubPath != "" && existingPrivPath != "" {
		publicKeyPath = existingPubPath
		privateKeyPath = existingPrivPath
	} else {
		log.Printf("Signature key paths missing in config, generating new key pair...")
		if err := sc.generateKeyPair(publicKeyPath, privateKeyPath); err != nil {
			log.Printf("Warning: Failed to generate RSA key pair: %v", err)
			log.Printf("Falling back to pseudo-random keys...")
			if err := sc.generatePseudoKeys(publicKeyPath, privateKeyPath); err != nil {
				log.Printf("Warning: Failed to generate pseudo keys: %v", err)
			}
		}
		if ygg, ok := migrated["yggdrasil"].(map[string]interface{}); ok {
			if serverCfg, ok := ygg["server"].(map[string]interface{}); ok {
				serverCfg["signature_public_key_path"] = publicKeyPath
				serverCfg["signature_private_key_path"] = privateKeyPath
			}
		}
	}

	data, err = yaml.Marshal(migrated)
	if err != nil {
		return fmt.Errorf("failed to marshal migrated config: %v", err)
	}

	// Atomic write: write a temp file first, then rename, so a crash never
	// leaves a half-written config.yaml behind.
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		return fmt.Errorf("failed to write migrated config: %v", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("failed to replace config file: %v", err)
	}

	log.Printf("Config file migrated to version %s at %s", config.ConfigVersion, path)
	return nil
}

// getExistingKeyPaths extracts the signature key paths from a raw config map.
func (sc *StartupController) getExistingKeyPaths(cfg map[string]interface{}) (string, string) {
	yggdrasil, _ := cfg["yggdrasil"].(map[string]interface{})
	serverCfg, _ := yggdrasil["server"].(map[string]interface{})
	pubPath, _ := serverCfg["signature_public_key_path"].(string)
	privPath, _ := serverCfg["signature_private_key_path"].(string)
	return pubPath, privPath
}

func (sc *StartupController) generateKeyPair(publicKeyPath, privateKeyPath string) error {
	privateKey, err := rsa.GenerateKey(rand.Reader, 4096)
	if err != nil {
		return fmt.Errorf("failed to generate RSA private key: %v", err)
	}

	privateKeyBytes := x509.MarshalPKCS1PrivateKey(privateKey)
	privateKeyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: privateKeyBytes,
	})

	if err := os.WriteFile(privateKeyPath, privateKeyPEM, 0600); err != nil {
		return fmt.Errorf("failed to write private key file: %v", err)
	}

	publicKeyBytes, err := x509.MarshalPKIXPublicKey(&privateKey.PublicKey)
	if err != nil {
		return fmt.Errorf("failed to marshal public key: %v", err)
	}
	publicKeyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "PUBLIC KEY",
		Bytes: publicKeyBytes,
	})

	if err := os.WriteFile(publicKeyPath, publicKeyPEM, 0644); err != nil {
		return fmt.Errorf("failed to write public key file: %v", err)
	}

	return nil
}

func (sc *StartupController) generatePseudoKeys(publicKeyPath, privateKeyPath string) error {
	publicPseudo := sc.generateRandomString(512)
	privatePseudo := sc.generateRandomString(1024)

	publicKeyContent := fmt.Sprintf("-----BEGIN PUBLIC KEY-----\n%s\n-----END PUBLIC KEY-----\n", publicPseudo)
	privateKeyContent := fmt.Sprintf("-----BEGIN RSA PRIVATE KEY-----\n%s\n-----END RSA PRIVATE KEY-----\n", privatePseudo)

	if err := os.WriteFile(publicKeyPath, []byte(publicKeyContent), 0644); err != nil {
		return fmt.Errorf("failed to write pseudo public key file: %v", err)
	}
	if err := os.WriteFile(privateKeyPath, []byte(privateKeyContent), 0600); err != nil {
		return fmt.Errorf("failed to write pseudo private key file: %v", err)
	}

	return nil
}

// generateRandomString produces a fixed-length string from a static charset.
// It is only used for the pseudo-random fallback signature keys.
func (sc *StartupController) generateRandomString(length int) string {
	const charset = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/="
	b := make([]byte, length)
	for i := range b {
		b[i] = charset[i%len(charset)]
	}
	return string(b)
}

type prefixedSource struct {
	source.Driver
	prefix string
}

func (s *prefixedSource) ReadUp(version uint) (r io.ReadCloser, identifier string, err error) {
	r, identifier, err = s.Driver.ReadUp(version)
	if err != nil {
		return nil, identifier, err
	}
	return s.wrapReader(r), identifier, nil
}

func (s *prefixedSource) ReadDown(version uint) (r io.ReadCloser, identifier string, err error) {
	r, identifier, err = s.Driver.ReadDown(version)
	if err != nil {
		return nil, identifier, err
	}
	return s.wrapReader(r), identifier, nil
}

func (s *prefixedSource) wrapReader(r io.ReadCloser) io.ReadCloser {
	if s.prefix == "" {
		return r
	}
	content, err := io.ReadAll(r)
	r.Close()
	if err != nil {
		return nil
	}

	tables := []string{
		"accounts", "profiles", "profile_properties", "sessions", "tokens", "profile_keys",
		"texture_list_skin", "texture_list_cape", "migration_journal",
	}

	sContent := string(content)
	for _, table := range tables {
		// Replace `table` with `prefix_table`
		sContent = strings.ReplaceAll(sContent, "`"+table+"`", "`"+s.prefix+table+"`")
		// Also handle foreign key references that might be like REFERENCES accounts (id)
		sContent = strings.ReplaceAll(sContent, "REFERENCES `"+table+"`", "REFERENCES `"+s.prefix+table+"`")
	}

	return io.NopCloser(strings.NewReader(sContent))
}

// maxEmbeddedMigrationVersion scans embedded .up.sql files and returns the
// highest migration version number found, or 0 if none.
func (sc *StartupController) maxEmbeddedMigrationVersion(f fs.FS) uint {
	entries, err := fs.ReadDir(f, ".")
	if err != nil {
		return 0
	}
	var max uint
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".up.sql") {
			continue
		}
		var v uint
		if _, err := fmt.Sscanf(name, "%d", &v); err == nil && v > max {
			max = v
		}
	}
	return max
}

// EnsureMigrations runs all pending database migrations via golang-migrate.
// It is idempotent — if the database is already at the latest version,
// migrate.ErrNoChange is silently ignored.
func (sc *StartupController) EnsureMigrations() error {
	cfg := config.AppConfig.Database
	// 用 Addr() 而非 Host：尊重 database.port（host/port 分离），与运行期
	// database/database.go 的 DSN 保持一致；否则非 3306 端口时启动即 fatal。
	dsn := fmt.Sprintf(
		"%s:%s@tcp(%s)/%s?charset=%s&parseTime=True&loc=Local&multiStatements=true",
		cfg.User, cfg.Password, cfg.Addr(), cfg.DBName, cfg.Charset,
	)

	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return fmt.Errorf("failed to open database for migration check: %v", err)
	}
	defer db.Close()

	if bootstrapErr := sc.ensureSchemaMigrationTable(db, cfg.TablePrefix); bootstrapErr != nil {
		return bootstrapErr
	}

	driver, err := mysqldriver.WithInstance(db, &mysqldriver.Config{
		MigrationsTable: cfg.TablePrefix + "schema_migrations",
	})
	if err != nil {
		return fmt.Errorf("failed to create migration driver: %v", err)
	}

	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		return fmt.Errorf("failed to create migration source from embedded files: %v", err)
	}

	// Wrap the source to handle table prefixes
	wrappedSrc := &prefixedSource{
		Driver: src,
		prefix: cfg.TablePrefix,
	}

	m, err := migrate.NewWithInstance("prefixed-iofs", wrappedSrc, cfg.DBName, driver)
	if err != nil {
		return fmt.Errorf("failed to create migrator: %v", err)
	}
	defer func() {
		_, dbErr := m.Close()
		if dbErr != nil {
			log.Printf("warning: migration close error: %v", dbErr)
		}
	}()

	// If the database version exceeds the highest available migration (e.g.
	// after a migration squash), golang-migrate cannot resolve the path.
	// Detect this and force the version down to the latest available.
	if dbVer, _, verErr := m.Version(); verErr == nil {
		if maxVer := sc.maxEmbeddedMigrationVersion(migrations.FS); maxVer > 0 && dbVer > maxVer {
			log.Printf("Database migration version %d exceeds latest embedded migration %d (post-squash state), resetting", dbVer, maxVer)
			if forceErr := m.Force(int(maxVer)); forceErr != nil {
				return fmt.Errorf("failed to force migration version to %d: %v", maxVer, forceErr)
			}
		}
	}

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		var dirtyErr migrate.ErrDirty
		if errors.As(err, &dirtyErr) {
			return fmt.Errorf("failed to run migrations: database is dirty at version %d; fix the migration state and force version before restarting", dirtyErr.Version)
		}
		return fmt.Errorf("failed to run migrations: %v", err)
	}

	version, dirty, _ := m.Version()
	log.Printf("Database migration completed at version %d (dirty: %t)", version, dirty)
	return nil
}

func (sc *StartupController) ensureSchemaMigrationTable(db *sql.DB, prefix string) error {
	query := "CREATE TABLE IF NOT EXISTS `" + prefix + "schema_migrations` (" +
		"`version` bigint NOT NULL," +
		"`dirty` boolean NOT NULL," +
		"PRIMARY KEY (`version`)" +
		")"
	if _, err := db.Exec(query); err != nil {
		return fmt.Errorf("failed to create schema_migrations table: %v", err)
	}
	return sc.normalizeSchemaMigrationsTable(db, prefix)
}

func (sc *StartupController) normalizeSchemaMigrationsTable(db *sql.DB, prefix string) error {
	tableName := prefix + "schema_migrations"
	hasServiceColumn, err := sc.schemaMigrationsColumnExists(db, tableName, "service")
	if err != nil {
		return err
	}

	pkColumns, err := sc.schemaMigrationsPrimaryKeyColumns(db, tableName)
	if err != nil {
		return err
	}

	if hasServiceColumn {
		var rowCount int
		if err := db.QueryRow("SELECT COUNT(*) FROM `" + tableName + "`").Scan(&rowCount); err != nil {
			return fmt.Errorf("failed to count schema_migrations rows: %v", err)
		}
		if rowCount > 1 {
			return fmt.Errorf("%s contains %d rows; cannot drop legacy service column automatically", tableName, rowCount)
		}

		if len(pkColumns) > 0 && (len(pkColumns) != 1 || pkColumns[0] != "version") {
			if _, err := db.Exec("ALTER TABLE `" + tableName + "` DROP PRIMARY KEY"); err != nil {
				return fmt.Errorf("failed to drop legacy schema_migrations primary key: %v", err)
			}
			pkColumns = nil
		}

		if _, err := db.Exec("ALTER TABLE `" + tableName + "` DROP COLUMN `service`"); err != nil {
			return fmt.Errorf("failed to drop legacy schema_migrations service column: %v", err)
		}
	}

	if len(pkColumns) == 1 && pkColumns[0] == "version" {
		return nil
	}
	if len(pkColumns) > 0 {
		if _, err := db.Exec("ALTER TABLE `" + tableName + "` DROP PRIMARY KEY"); err != nil {
			return fmt.Errorf("failed to drop schema_migrations primary key: %v", err)
		}
	}
	if _, err := db.Exec("ALTER TABLE `" + tableName + "` ADD PRIMARY KEY (`version`)"); err != nil {
		return fmt.Errorf("failed to add schema_migrations version primary key: %v", err)
	}

	return nil
}

func (sc *StartupController) schemaMigrationsColumnExists(db *sql.DB, tableName string, column string) (bool, error) {
	const query = `
                SELECT COUNT(*)
                FROM information_schema.COLUMNS
                WHERE TABLE_SCHEMA = DATABASE()
                        AND TABLE_NAME = ?
                        AND COLUMN_NAME = ?
        `

	var count int
	if err := db.QueryRow(query, tableName, column).Scan(&count); err != nil {
		return false, fmt.Errorf("failed to check %s %s column: %v", tableName, column, err)
	}
	return count > 0, nil
}

func (sc *StartupController) schemaMigrationsPrimaryKeyColumns(db *sql.DB, tableName string) ([]string, error) {
	const query = `
                SELECT COLUMN_NAME
                FROM information_schema.KEY_COLUMN_USAGE
                WHERE TABLE_SCHEMA = DATABASE()
                        AND TABLE_NAME = ?
                        AND CONSTRAINT_NAME = 'PRIMARY'
                ORDER BY ORDINAL_POSITION
        `

	rows, err := db.Query(query, tableName)
	if err != nil {
		return nil, fmt.Errorf("failed to check schema_migrations primary key: %v", err)
	}
	defer rows.Close()

	var pkColumns []string
	for rows.Next() {
		var column string
		if err := rows.Scan(&column); err != nil {
			return nil, fmt.Errorf("failed to read schema_migrations primary key: %v", err)
		}
		pkColumns = append(pkColumns, column)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate schema_migrations primary key: %v", err)
	}

	return pkColumns, nil
}

func (sc *StartupController) FetchMetadata() error {
	coreAPIClient := utils.GetCoreAPIClient()
	if coreAPIClient == nil {
		log.Println("Metadata fetch skipped: CoreAPI client not configured")
		return nil
	}

	client, err := coreAPIClient.GetClient(context.Background())
	if err != nil {
		return fmt.Errorf("failed to get CoreAPI client: %v", err)
	}

	var meta clients.CoreMetadata
	if err := sc.doJSONRequest(client, "GET", config.AppConfig.CoreAPI.BaseURL+"/", nil, &meta); err != nil {
		return err
	}

	config.AppConfig.Runtime.SiteURL = meta.Site.URL
	config.AppConfig.Runtime.FrontendURL = meta.Site.FrontendURL
	log.Printf("Fetched runtime config: SiteURL=%s, FrontendURL=%s", config.AppConfig.Runtime.SiteURL, config.AppConfig.Runtime.FrontendURL)
	return nil
}

func (sc *StartupController) FetchInternalKey() error {
	coreAPIClient := utils.GetCoreAPIClient()
	if coreAPIClient == nil {
		log.Println("Internal key fetch skipped: CoreAPI client not configured")
		return nil
	}

	client, err := coreAPIClient.GetClient(context.Background())
	if err != nil {
		return fmt.Errorf("failed to get CoreAPI client: %v", err)
	}

	reqBody := map[string]string{
		"name": config.AppConfig.Microservice.Name,
	}
	var resp struct {
		Key string `json:"internal_key"`
	}
	if err := sc.doJSONRequest(client, "POST", config.AppConfig.CoreAPI.BaseURL+"/services/auth-key", reqBody, &resp); err != nil {
		return fmt.Errorf("failed to fetch temporary internal key: %v", err)
	}

	config.AppConfig.Runtime.InternalKey = resp.Key
	log.Println("Temporary internal key fetched successfully")
	return nil
}

func (sc *StartupController) RegisterService() error {
	cfg := config.AppConfig.Microservice
	if cfg.Name == "" {
		log.Println("Microservice registration skipped: name not configured")
		return nil
	}

	coreAPIClient := utils.GetCoreAPIClient()
	if coreAPIClient == nil {
		log.Println("Microservice registration skipped: CoreAPI client not configured")
		return nil
	}

	client, err := coreAPIClient.GetClient(context.Background())
	if err != nil {
		return fmt.Errorf("failed to get CoreAPI client: %v", err)
	}

	// 1. Register Presence
	yggMeta := NewYggdrasilController().GetMetadata()
	presenceReq := clients.PresenceRequest{
		Name:          cfg.Name,
		TTLSeconds:    cfg.TTLSeconds,
		SecurityLevel: 0, // Level 0 to allow anonymous relay for Yggdrasil
		Scope: &clients.PresenceScope{
			Name:          "yggdrasil-api",
			FrontendAreas: []string{"webui-dash"},
		},
		RootMetadata: map[string]interface{}{
			"yggdrasil": yggMeta,
		},
	}

	if err := sc.doJSONRequest(client, "POST", config.AppConfig.CoreAPI.BaseURL+"/services/presence", presenceReq, nil); err != nil {
		return fmt.Errorf("failed to register presence: %v", err)
	}
	log.Printf("Microservice presence registered: %s", cfg.Name)

	// 2. Register Relay Rules
	base := strings.TrimRight(cfg.RelayURL, "/")
	prefix := cfg.RelayPathPrefix
	if prefix == "" {
		prefix = config.DefaultRelayPathPrefix
	}
	relays := buildRelayRules(base, prefix)

	relayReq := clients.RelayRequest{
		Name:   cfg.Name,
		Relays: relays,
	}
	if err := sc.doJSONRequest(client, "POST", config.AppConfig.CoreAPI.BaseURL+"/services/relay", relayReq, nil); err != nil {
		return fmt.Errorf("failed to register relay rules: %v", err)
	}
	log.Printf("Microservice relay rules registered for %d paths", len(relays))

	return sc.FetchInternalKey()
}

func buildRelayRules(base string, prefix string) []clients.RelayRule {
	base = strings.TrimRight(base, "/")
	prefix = strings.TrimRight(prefix, "/")
	paths := []string{
		"/",
		"/authserver",
		"/sessionserver",
		"/api/profiles/minecraft",
		"/textures",
		"/previews",
		"/texture",
		"/skin",
		"/skins",
		"/minecraftservices",
		"/register",
		"/internal/migrations",
		"/player",
		"/mojang",
		"/admin",
	}

	relays := make([]clients.RelayRule, 0, len(paths))
	for _, path := range paths {
		relays = append(relays, clients.RelayRule{
			Dest:   prefix + path,
			Source: base + path,
		})
	}
	return relays
}

func (sc *StartupController) doJSONRequest(client *http.Client, method, url string, body, result interface{}) error {
	var bodyReader io.Reader
	if body != nil {
		jsonBody, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewBuffer(jsonBody)
	}

	req, err := http.NewRequest(method, url, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("API returned status %d", resp.StatusCode)
	}

	if result != nil {
		return json.NewDecoder(resp.Body).Decode(result)
	}

	return nil
}
