package server

import (
	"context"
	"fmt"
	"os"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/internal/config"
	"github.com/komari-monitor/komari/internal/pki"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"github.com/komari-monitor/komari/utils"
	logger "github.com/komari-monitor/komari/utils/log"
	agent_runtime "github.com/komari-monitor/komari/web/agent"
)

// Bootstrap initializes the data directory, primary database, and settings.
func (a *App) Bootstrap() error {
	if err := os.MkdirAll("./data/theme", os.ModePerm); err != nil {
		return fmt.Errorf("failed to create theme directory: %w", err)
	}
	if err := os.MkdirAll("./data/plugin", os.ModePerm); err != nil {
		return fmt.Errorf("failed to create plugin directory: %w", err)
	}
	if err := os.MkdirAll("./data/plugin-data", os.ModePerm); err != nil {
		return fmt.Errorf("failed to create plugin storage directory: %w", err)
	}

	// PierOps: initialize Ed25519 operation ticket signing key outside SQLite.
	pubKey, keyID, generated, err := agent_runtime.InitSigningKey("")
	if err != nil {
		return fmt.Errorf("failed to initialize operation ticket signing key: %w", err)
	}
	if generated {
		logger.Infof("pierops", "generated Ed25519 ticket signing key (id=%s): %s", keyID, pubKey)
	} else {
		logger.Infof("pierops", "loaded Ed25519 ticket signing key (id=%s): %s", keyID, pubKey)
	}

	dbcore.SetVersionID(utils.CurrentVersion + "-" + utils.VersionHash)
	if err := dbcore.Initialize(); err != nil {
		return fmt.Errorf("failed to initialize database: %w", err)
	}
	a.dbReady = true
	a.addCleanup("database", func(context.Context) error { return dbcore.Close() })

	// PierOps Identity (P10.2): initialize Issuing CA only when explicitly
	// configured; never auto-generate a Root CA on normal startup, and enforce
	// cryptographic separation from the Ed25519 operation ticket key.
	ticketPub, _ := v2.ParsePublicKey(pubKey)
	pkiSvc, err := pki.InitFromEnv(dbcore.GetDBInstance(), ticketPub)
	if err != nil {
		return fmt.Errorf("failed to initialize PierOps PKI: %w", err)
	}
	if pkiSvc.Enabled() {
		logger.Infof("pierops", "loaded Issuing CA (ca_id=%s trust_domain=%s)", pkiSvc.Authority().IssuingCAID(), pkiSvc.Authority().TrustDomain())
	} else {
		logger.Infof("pierops", "PierOps Identity PKI is disabled (no Issuing CA configured)")
	}

	gin.SetMode(gin.ReleaseMode)
	settings, err := config.GetManyAs[config.Settings]()
	if err != nil {
		return fmt.Errorf("failed to load settings: %w", err)
	}
	a.settings = settings
	return nil
}
