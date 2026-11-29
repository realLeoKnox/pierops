package cmd

import (
	"bytes"
	"encoding/json"
	"github.com/komari-monitor/komari-agent/internal/delivery"
	"testing"
)

func TestInstallPlanCommand(t *testing.T) {
	var out bytes.Buffer
	c := newPlanInstallCommand()
	c.SetOut(&out)
	c.SetArgs([]string{"--arch", "arm64", "--with-net-helper"})
	if err := c.Execute(); err != nil {
		t.Fatal(err)
	}
	var p delivery.Plan
	if err := json.Unmarshal(out.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.ExecutionSupported || p.Arch != "arm64" || len(p.Components) != 2 {
		t.Fatalf("unexpected command result: %+v", p)
	}
}
