// Package delivery provides the P10.6 installation plan. It has no downloader,
// credential reader, service manager, filesystem writer or executor.
package delivery

import "errors"

type Options struct {
	OS            string
	Arch          string
	WithNetHelper bool
}

type Plan struct {
	Mode               string   `json:"mode"`
	ExecutionSupported bool     `json:"execution_supported"`
	OS                 string   `json:"os"`
	Arch               string   `json:"arch"`
	Profile            string   `json:"profile"`
	Components         []string `json:"components"`
	Steps              []string `json:"steps"`
	Pending            []string `json:"pending"`
}

// BuildPlan describes the requested target; it does not inspect or certify the
// current host, existing identity, permissions, dependencies or artifact trust.
func BuildPlan(o Options) (Plan, error) {
	if o.OS != "linux" || (o.Arch != "amd64" && o.Arch != "arm64") {
		return Plan{}, errors.New("installation planning supports linux amd64/arm64 only")
	}
	p := Plan{
		Mode: "plan_only", OS: o.OS, Arch: o.Arch, Profile: "monitoring_only",
		Components: []string{"pierops-agent"},
		Steps: []string{
			"inspect host, existing service and identity; preserve local policy",
			"verify signed release manifest against separately pinned release trust",
			"verify platform, version floor and artifact digest before staging",
			"enroll only if no established identity exists, via trusted HTTPS and hidden stdin",
			"prepare reviewed service isolation and monitoring-only local defaults",
			"confirm mTLS connectivity before declaring installation successful",
		},
		Pending: []string{"release signature verification", "host preflight", "idempotent installer", "service isolation", "upgrade and recovery executor"},
	}
	if o.WithNetHelper {
		p.Components = append(p.Components, "pierops-net-helper")
		p.Steps = append(p.Steps, "stage optional helper separately; network writes stay disabled until local approval")
	}
	return p, nil
}
