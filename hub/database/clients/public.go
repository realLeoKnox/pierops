package clients

import (
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"gorm.io/gorm"
)

// Public views are independent of the caller's management privileges. Use a
// positive set: deleted nodes can still have reports and retained metrics.
func publicNodes() *gorm.DB {
	return dbcore.GetDBInstance().Model(&models.Client{}).Where("hidden = ? AND uuid <> ?", false, "")
}

func PublicIDs() (map[string]bool, error) {
	var ids []string
	if err := publicNodes().Pluck("uuid", &ids).Error; err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// Select only display fields, never credentials, addresses or private notes.
func PublicNodes() ([]models.Client, error) {
	var nodes []models.Client
	err := publicNodes().Select("uuid", "name", "cpu_name", "virtualization", "arch", "cpu_cores", "cpu_physical_cores", "os", "kernel_version", "gpu_name", "region", "public_remark", "mem_total", "swap_total", "disk_total", "weight", "group", "tags", "traffic_limit", "traffic_limit_type", "created_at", "updated_at").Find(&nodes).Error
	return nodes, err
}
