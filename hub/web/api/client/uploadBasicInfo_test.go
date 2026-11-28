package client

import (
	"net"
	"testing"
	"time"

	"github.com/komari-monitor/komari/cmd/flags"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/config"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"github.com/komari-monitor/komari/utils/geoip"
)

type staticGeoIPProvider struct {
	name string
	iso  string
}

func (p staticGeoIPProvider) Name() string {
	return p.name
}

func (p staticGeoIPProvider) GetGeoInfo(ip net.IP) (*geoip.GeoInfo, error) {
	return &geoip.GeoInfo{ISOCode: p.iso, Name: p.iso}, nil
}

func (p staticGeoIPProvider) UpdateDatabase() error {
	return nil
}

func (p staticGeoIPProvider) Close() error {
	return nil
}

func TestV2BasicInfoFillsRegionFromGeoIP(t *testing.T) {
	flags.DatabaseType = "sqlite"
	flags.DatabaseFile = "file:v2_basic_info_geoip?mode=memory&cache=shared"

	db := dbcore.GetDBInstance()
	if err := config.Set(config.GeoIpEnabledKey, true); err != nil {
		t.Fatalf("enable geoip: %v", err)
	}

	oldProvider := geoip.CurrentProvider
	geoip.CurrentProvider = staticGeoIPProvider{name: t.Name(), iso: "SG"}
	t.Cleanup(func() {
		geoip.CurrentProvider = oldProvider
	})

	clientUUID := "client-v2-geoip"
	now := time.Now().UTC()
	if err := db.Create(&models.Client{
		UUID:      clientUUID,
		Token:     "token-v2-geoip",
		Name:      "client_v2_geoip",
		CreatedAt: now,
		UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("create client: %v", err)
	}

	resp := handleV2RPC(clientUUID, v2.Request{
		JSONRPC: v2.Version,
		Method:  v2.MethodAgentBasicInfo,
		Params: map[string]interface{}{
			"info": map[string]interface{}{
				"ipv4": "8.8.8.8",
			},
		},
		ID: "basic-info",
	}, false)
	if resp.Error != nil {
		t.Fatalf("v2 basic info failed: %+v", resp.Error)
	}

	var got models.Client
	if err := db.First(&got, "uuid = ?", clientUUID).Error; err != nil {
		t.Fatalf("load client: %v", err)
	}
	want := geoip.GetRegionUnicodeEmoji("SG")
	if got.Region != want {
		t.Fatalf("expected GeoIP region to be saved, got %q", got.Region)
	}
}

func TestV2BasicInfoIgnoresM2MetadataAndBlocksAdminColumns(t *testing.T) {
	flags.DatabaseType = "sqlite"
	flags.DatabaseFile = "file:v2_basic_info_allowlist?mode=memory&cache=shared"

	db := dbcore.GetDBInstance()
	clientUUID := "client-v2-allowlist"
	now := time.Now().UTC()
	if err := db.Create(&models.Client{
		UUID:      clientUUID,
		Token:     "original-token-value",
		Name:      "original-name",
		Hidden:    false,
		CreatedAt: now,
		UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("create client: %v", err)
	}

	resp := handleV2RPC(clientUUID, v2.Request{
		JSONRPC: v2.Version,
		Method:  v2.MethodAgentBasicInfo,
		Params: map[string]interface{}{
			"info": map[string]interface{}{
				"cpu_name":           "Intel Xeon",
				"cpu_cores":          4,
				"cpu_physical_cores": 2,
				"arch":               "amd64",
				"os":                 "Debian GNU/Linux 13 (trixie)",
				"kernel_version":     "6.12.0",
				"mem_total":          2048000000,
				"swap_total":         0,
				"disk_total":         16000000000,
				"virtualization":     "kvm",
				"version":            "pierops-p1-test",
				"pierops_policy":     2,
				"capabilities":       []string{"ping", "pierops_m2", "file.read"},
				"token":              "overwritten-token",
				"name":               "overwritten-name",
				"hidden":             true,
			},
		},
		ID: "basic-info-m2",
	}, false)
	if resp.Error != nil {
		t.Fatalf("v2 basic info with M2 metadata failed: %+v", resp.Error)
	}

	var got models.Client
	if err := db.First(&got, "uuid = ?", clientUUID).Error; err != nil {
		t.Fatalf("load client: %v", err)
	}
	if got.CpuName != "Intel Xeon" || got.CpuCores != 4 || got.Arch != "amd64" || got.OS != "Debian GNU/Linux 13 (trixie)" || got.MemTotal != 2048000000 {
		t.Fatalf("expected basic info fields persisted, got %+v", got)
	}
	if got.Token != "original-token-value" || got.Name != "original-name" || got.Hidden {
		t.Fatalf("admin-managed columns must not be overwritten by basic_info, got token=%q name=%q hidden=%v", got.Token, got.Name, got.Hidden)
	}
}
