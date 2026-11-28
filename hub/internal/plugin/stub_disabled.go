//go:build !pierops_plugins

package plugin

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/database/models"
)

// ErrDisabled is returned when plugin runtime support is compiled out of the
// default PierOps build (enable with -tags pierops_plugins).
var ErrDisabled = errors.New("plugin runtime is disabled in this PierOps build")

// ErrPermissionApprovalRequired is kept for API compatibility with callers.
var ErrPermissionApprovalRequired = errors.New("plugin permissions require approval")

// ErrNotInstalled is kept for API compatibility with callers.
var ErrNotInstalled = errors.New("plugin is not installed")

// Info describes one installed plugin for the admin surface.
type Info struct {
	models.Plugin
	Enabled   bool   `json:"enabled"`
	Running   bool   `json:"running"`
	LastError string `json:"last_error"`
}

func Init(_ *gin.Engine) {}

func LoadAll() error { return nil }

func CloseAll() error { return nil }

func WrapHandler(next http.Handler) http.Handler { return next }

func HTMLInjectHandler(next http.Handler) http.Handler { return next }

func List() []Info { return []Info{} }

func GetLogs(_ string) string { return "" }

func SetEnabled(_ string, _, _ bool) error { return ErrDisabled }

func Reload(_ string) error { return ErrDisabled }

func Delete(_ string) error { return ErrDisabled }

func InstallZip(_ string) (models.Plugin, error) { return models.Plugin{}, ErrDisabled }

func Manifest(_ string) (models.Plugin, error) { return models.Plugin{}, ErrDisabled }

func GetConfiguration(_ string) (map[string]any, error) { return nil, ErrDisabled }

func SaveConfiguration(_ string, _ map[string]any) error { return ErrDisabled }

func ResolveFile(_, _ string) (string, error) { return "", ErrDisabled }

func ResolvePublicFile(_, _ string) (string, error) { return "", ErrDisabled }

func CheckKomariVersion(_ string) error { return ErrDisabled }
