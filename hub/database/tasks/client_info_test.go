package tasks

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/komari-monitor/komari/cmd/flags"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
)

func TestTaskAssetInfoReflectsBasicReportWithoutPrivateFields(t *testing.T) {
	flags.DatabaseType = flags.DatabaseTypeSQLite
	flags.DatabaseFile = "file:task_asset_info?mode=memory&cache=shared"
	db := dbcore.GetDBInstance()
	const node = "task-asset-node"
	if err := db.Create(&models.Client{UUID: node, Name: "asset-name", Token: "test-only-sensitive-agent-token", Remark: "private-owner-remark"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&models.Client{}).Where("uuid = ?", node).Updates(map[string]any{"cpu_name": "Test CPU", "os": "Test Linux", "cpu_cores": 2, "arch": "amd64"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := CreateTask("task-asset-info", []string{node}, "true"); err != nil {
		t.Fatal(err)
	}
	if err := SaveTaskResult("task-asset-info", node, "done", 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	result, err := GetSpecificTaskResult("task-asset-info", node)
	if err != nil {
		t.Fatal(err)
	}
	if result.ClientInfo.CpuName != "Test CPU" || result.ClientInfo.Name != "asset-name" || result.ClientInfo.OS != "Test Linux" {
		t.Fatal("basic info missing", result.ClientInfo)
	}
	all, err := GetTaskResultsByTaskId("task-asset-info")
	if err != nil || len(all) != 1 || all[0].ClientInfo.Arch != "amd64" {
		t.Fatal("list missing info", err)
	}
	raw, _ := json.Marshal(result)
	for _, secret := range []string{"test-only-sensitive-agent-token", "private-owner-remark", `"token"`, `"remark"`} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("task response leaked private client field")
		}
	}
}
