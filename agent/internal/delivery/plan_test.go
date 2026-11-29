package delivery

import "testing"

func TestPlanPreservesMonitoringOnlyDefaults(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, helper := range []bool{false, true} {
			p, err := BuildPlan(Options{OS: "linux", Arch: arch, WithNetHelper: helper})
			if err != nil {
				t.Fatal(err)
			}
			wantComponents := 1
			if helper {
				wantComponents++
			}
			if p.ExecutionSupported || p.Profile != "monitoring_only" || p.Mode != "plan_only" || len(p.Components) != wantComponents {
				t.Fatalf("unsafe installation plan: %+v", p)
			}
		}
	}
	for _, o := range []Options{{OS: "darwin", Arch: "arm64"}, {OS: "linux", Arch: "386"}} {
		if _, err := BuildPlan(o); err == nil {
			t.Fatal("unsupported target accepted")
		}
	}
}
