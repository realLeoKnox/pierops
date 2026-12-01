package server

import (
	"context"
	"errors"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
	"log"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/komari-monitor/komari-agent/internal/provisioning"
)

type monitoringSource struct {
	receiver      *provisioning.Receiver
	base          v2.MonitoringConfig
	report, basic time.Duration
}

var activeMonitoring atomic.Pointer[monitoringSource]

func monitoringPeriods() (time.Duration, time.Duration) {
	report, basic := time.Duration(flags.Interval*float64(time.Second)), time.Duration(flags.InfoReportInterval)*time.Minute
	if source := activeMonitoring.Load(); source != nil {
		caps := flags.ProvisioningCapabilities()
		report, basic = source.report, source.basic
		effective, status := source.receiver.Effective(source.base, caps, caps, time.Now().UTC())
		if status == "active" {
			report = time.Duration(effective.ReportIntervalSeconds) * time.Second
			basic = time.Duration(effective.BasicInfoMinutes) * time.Minute
		}
	}
	if report < time.Second {
		report = time.Second
	}
	if basic < time.Minute {
		basic = time.Minute
	}
	return report, basic
}
func StartProvisioning(ctx context.Context) (func(), error) {
	if flags.ProvisioningManifest == "" {
		return func() {}, nil
	}
	if runtime.GOOS != "linux" || flags.AuthMode != "mtls" || currentHubTransport() == nil {
		return nil, errors.New("secure provisioning requires supported Linux mTLS runtime")
	}
	m, err := provisioning.LoadRuntimeManifest(flags.ProvisioningManifest)
	if err != nil {
		return nil, err
	}
	protected := []string{m.StateDirectory, m.KeyDirectory, flags.IdentityDir}
	if m.FenceDirectory != "" {
		protected = append(protected, m.FenceDirectory)
	}
	for i, path := range protected {
		for _, other := range protected[i+1:] {
			if pathOverlap(path, other) {
				return nil, errors.New("provisioning and identity directories must be independent")
			}
		}
	}
	protected = append(protected, filepath.Dir(flags.ProvisioningManifest))
	for _, path := range protected {
		for _, root := range strings.Split(flags.FileRoots, ";") {
			if root = strings.TrimSpace(root); root != "" && pathOverlap(path, root) {
				return nil, errors.New("file roots overlap provisioning state")
			}
		}
	}
	receiver, err := m.Open(currentHubTransport().Metadata().NodeUUID)
	if err != nil {
		return nil, err
	}
	var apply func()
	if m.ApplyMonitoring {
		caps := flags.ProvisioningCapabilities()
		// Restore and recheck durable active state before monitoring starts. A
		// candidate may be expired; base monitoring still runs with its watermark.
		if applyErr := receiver.Activate(caps, caps, time.Now().UTC()); applyErr != nil {
			if _, stateErr := receiver.Status(); stateErr != nil {
				receiver.Close()
				return nil, applyErr
			}
		}
		source := &monitoringSource{receiver: receiver, report: time.Duration(flags.Interval * float64(time.Second)), basic: time.Duration(flags.InfoReportInterval) * time.Minute, base: v2.MonitoringConfig{ReportIntervalSeconds: int(flags.Interval), BasicInfoMinutes: flags.InfoReportInterval}}
		if source.base.ReportIntervalSeconds < 1 {
			source.base.ReportIntervalSeconds = 1
		}
		if source.base.BasicInfoMinutes < 1 {
			source.base.BasicInfoMinutes = 1
		}
		activeMonitoring.Store(source)
		apply = func() {
			caps := flags.ProvisioningCapabilities()
			if err := receiver.Activate(caps, caps, time.Now().UTC()); err != nil {
				log.Print("secure monitoring configuration not activated")
			}
		}
	}
	var lastReport v2.ConfigActiveReport
	var lastReportedAt time.Time
	task, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)

		receiver.RunSyncReporting(task, currentHubTransport(), time.Duration(m.PollSeconds)*time.Second, func() ([]string, []string) { caps := flags.ProvisioningCapabilities(); return caps, caps }, apply, func(stage string) { log.Printf("secure provisioning %s unavailable; bounded retry", stage) }, func(ctx context.Context) error {
			report := time.Duration(flags.Interval * float64(time.Second))
			basic := time.Duration(flags.InfoReportInterval) * time.Minute
			if source := activeMonitoring.Load(); source != nil {
				report = source.report
				basic = source.basic
			}
			if report < time.Second {
				report = time.Second
			}
			if basic < time.Minute {
				basic = time.Minute
			}
			caps := flags.ProvisioningCapabilities()
			snapshot, err := receiver.ActivitySnapshotMode(v2.EffectiveMonitoring{ReportSeconds: report.Seconds(), BasicMinutes: int(basic / time.Minute)}, caps, caps, time.Now().UTC(), m.ApplyMonitoring)
			if err != nil {
				return nil
			}
			if snapshot == lastReport && time.Since(lastReportedAt) < 15*time.Second {
				return nil
			}
			if err := receiver.ReportActivity(ctx, currentHubTransport(), snapshot); err != nil {
				return err
			}
			lastReport = snapshot
			lastReportedAt = time.Now()
			return nil
		})

	}()
	var once sync.Once
	return func() { once.Do(func() { cancel(); <-done; activeMonitoring.Store(nil); receiver.Close() }) }, nil
}
func pathOverlap(a, b string) bool {
	a, e := filepath.EvalSymlinks(a)
	if e != nil {
		return true
	}
	b, e = filepath.EvalSymlinks(b)
	if e != nil {
		return true
	}
	contains := func(parent, child string) bool {
		p, e := filepath.Rel(parent, child)
		return e == nil && p != ".." && !strings.HasPrefix(p, ".."+string(filepath.Separator))
	}
	return contains(a, b) || contains(b, a)
}
