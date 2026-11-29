package flags_pkg

import (
	"encoding/json"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
	"sync"
)

var startupConfig struct {
	sync.RWMutex
	values map[string]interface{}
}

// CaptureStartupConfig runs after all configuration sources and discovery have
// been applied. Credentials are redacted before entering the snapshot.
func CaptureStartupConfig(extra map[string]interface{}) error {
	raw, err := json.Marshal(GlobalConfig)
	if err != nil {
		return err
	}
	var values map[string]interface{}
	if err := json.Unmarshal(raw, &values); err != nil {
		return err
	}
	for key, value := range extra {
		values[key] = value
	}
	startupConfig.Lock()
	startupConfig.values = v2.RedactStartupConfig(values)
	startupConfig.Unlock()
	return nil
}

func StartupConfig() map[string]interface{} {
	startupConfig.RLock()
	defer startupConfig.RUnlock()
	if startupConfig.values == nil {
		return nil
	}
	values := make(map[string]interface{}, len(startupConfig.values))
	for key, value := range startupConfig.values {
		values[key] = value
	}
	return v2.RedactStartupConfig(values)
}
