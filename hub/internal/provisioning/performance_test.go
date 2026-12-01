//go:build unix

package provisioning

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/komari-monitor/komari/database/models"
	v2 "github.com/komari-monitor/komari/protocol/v2"
)

func profileCPU() float64 {
	var r syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &r)
	return float64(r.Utime.Sec+r.Stime.Sec) + float64(r.Utime.Usec+r.Stime.Usec)/1e6
}
func profilePeakRSS() int64 {
	var r syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &r)
	if runtime.GOOS == "darwin" {
		return int64(r.Maxrss)
	}
	return int64(r.Maxrss) * 1024
}
func profileFiles(path string) int64 {
	var size int64
	for _, p := range []string{path, path + "-wal"} {
		if i, e := os.Stat(p); e == nil {
			size += i.Size()
		}
	}
	return size
}
func latencyQuantiles(samples []time.Duration) (float64, float64) {
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	return float64(samples[(len(samples)-1)/2]) / 1e6, float64(samples[(len(samples)-1)*95/100]) / 1e6
}

// Manual synthetic measurement, not a production benchmark or acceptance
// substitute. Every operation retains full-history fence verification.
func TestProvisioningSyntheticProfile(t *testing.T) {
	if os.Getenv("PIEROPS_PERF") != "1" {
		t.Skip("manual isolated profile: PIEROPS_PERF=1")
	}
	for _, scenario := range []struct{ nodes, revisions int }{{1, 1}, {10, 5}, {50, 1}, {10, 10}, {50, 10}, {50, 50}, {100, 10}} {
		t.Run(fmt.Sprintf("nodes-%d-revisions-%d", scenario.nodes, scenario.revisions), func(t *testing.T) {
			s, _, _, path := fenceFixture(t)
			ctx := context.Background()
			nodes := make([]string, scenario.nodes)
			for i := range nodes {
				if i == 0 {
					nodes[i] = configTestNode
				} else {
					nodes[i] = fmt.Sprintf("%08x-1111-4111-8111-%012x", i+1, i+1)
					if e := s.db.Create(&models.Client{UUID: nodes[i], Token: "synthetic-disabled-" + nodes[i]}).Error; e != nil {
						t.Fatal(e)
					}
				}
			}
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			cpu := profileCPU()
			start := time.Now()
			size := profileFiles(path)
			var pub, read, ack, active []time.Duration
			heads := make(map[string]Publication)
			for revision := 0; revision < scenario.revisions; revision++ {
				for i, node := range nodes {
					p := configAt(uint64(revision))
					p.NodeUUID = node
					at := time.Now()
					publication, e := s.Publish(ctx, node, "owner-test", fmt.Sprintf("profile-%d-%d", i, revision), p)
					pub = append(pub, time.Since(at))
					if e != nil {
						t.Fatal(e)
					}
					heads[node] = publication
					at = time.Now()
					if _, e = s.Current(ctx, node); e != nil {
						t.Fatal(e)
					}
					read = append(read, time.Since(at))
					at = time.Now()
					if _, e = s.Acknowledge(ctx, node, ackSerial, ackFingerprint, publicationAck(publication)); e != nil {
						t.Fatal(e)
					}
					ack = append(ack, time.Since(at))
					r := v2.ConfigActiveReport{Version: 1, AcceptedRevision: uint64(revision + 1), ActiveRevision: uint64(revision + 1), ActiveDigest: publication.Digest, ApplyStatus: "active", Effective: v2.EffectiveMonitoring{ReportSeconds: 3, BasicMinutes: 5}}
					at = time.Now()
					if _, e = s.RecordActivity(ctx, node, ackSerial, ackFingerprint, r); e != nil {
						t.Fatal(e)
					}
					active = append(active, time.Since(at))
				}
			}
			elapsed := time.Since(start)
			cpuUsed := profileCPU() - cpu
			runtime.GC()
			runtime.ReadMemStats(&after)
			p50, p95 := latencyQuantiles(pub)
			r50, r95 := latencyQuantiles(read)
			a50, a95 := latencyQuantiles(ack)
			x50, x95 := latencyQuantiles(active)
			var countBefore, countAfter int64
			s.db.Model(&models.OperationAudit{}).Count(&countBefore)
			idleCPU := profileCPU()
			idleStart := time.Now()
			for round := 0; round < 5; round++ {
				for _, node := range nodes {
					if _, e := s.Sync(ctx, node, uint64(scenario.revisions)); e != nil {
						t.Fatal(e)
					}
					if _, e := s.Acknowledge(ctx, node, ackSerial, ackFingerprint, publicationAck(heads[node])); e != nil {
						t.Fatal(e)
					}
					r := v2.ConfigActiveReport{Version: 1, AcceptedRevision: uint64(scenario.revisions), ActiveRevision: uint64(scenario.revisions), ActiveDigest: heads[node].Digest, ApplyStatus: "active", Effective: v2.EffectiveMonitoring{ReportSeconds: 3, BasicMinutes: 5}}
					if _, e := s.RecordActivity(ctx, node, ackSerial, ackFingerprint, r); e != nil {
						t.Fatal(e)
					}
				}
			}
			idleElapsed := time.Since(idleStart)
			idleUsed := profileCPU() - idleCPU
			s.db.Model(&models.OperationAudit{}).Count(&countAfter)
			if countAfter != countBefore {
				t.Fatal("idle reports appended audit history")
			}

			recoveryStarted := time.Now()
			recoveryPages := 0
			if scenario.revisions > 1 {
				var anchor configRevision
				if e := s.db.Where("node_uuid = ? AND revision = ?", nodes[0], 1).First(&anchor).Error; e != nil {
					t.Fatal(e)
				}
				q := v2.ConfigRecoveryRequest{Version: 1, BaseRevision: 1, AnchorDigest: anchor.EnvelopeDigest, Cursor: 1, CursorDigest: anchor.EnvelopeDigest}
				for {
					page, e := s.Recovery(ctx, nodes[0], q)
					if e != nil {
						t.Fatal(e)
					}
					recoveryPages++
					if page.Page.HeadRevision == page.TargetRevision {
						break
					}
					q.TargetRevision = page.TargetRevision
					q.TargetDigest = page.TargetDigest
					q.HistoryDigest = page.HistoryDigest
					q.Cursor = page.Page.HeadRevision
					q.CursorDigest = v2.ConfigEnvelopeDigest(page.Page.Configs[len(page.Page.Configs)-1])
				}
			}
			recoveryElapsed := time.Since(recoveryStarted)
			var failures atomic.Int64
			var workers sync.WaitGroup
			concurrentStart := time.Now()
			for worker := 0; worker < 8; worker++ {
				workers.Add(1)
				go func(worker int) {
					defer workers.Done()
					for round := 0; round < 5; round++ {
						call, cancel := context.WithTimeout(ctx, 15*time.Second)
						_, e := s.Current(call, nodes[(worker+round)%len(nodes)])
						cancel()
						if e != nil {
							failures.Add(1)
						}
					}
				}(worker)
			}
			workers.Wait()
			t.Logf("PROFILE_RECOVERY nodes=%d revisions_each=%d recovery_pages=%d recovery_wall_seconds=%.6f concurrency=8 concurrent_requests=40 concurrent_failures=%d concurrent_wall_seconds=%.3f", scenario.nodes, scenario.revisions, recoveryPages, recoveryElapsed.Seconds(), failures.Load(), time.Since(concurrentStart).Seconds())
			t.Logf("PROFILE nodes=%d revisions_each=%d published=%d publish_p50_ms=%.3f publish_p95_ms=%.3f read_p50_ms=%.3f read_p95_ms=%.3f ack_p50_ms=%.3f ack_p95_ms=%.3f active_p50_ms=%.3f active_p95_ms=%.3f db_wal_growth_bytes=%d cpu_seconds=%.3f wall_seconds=%.3f retained_heap_bytes=%d allocated_bytes=%d idle_rounds=5 idle_wall_seconds=%.3f idle_cpu_seconds=%.3f idle_audit_growth=%d process_lifetime_peak_rss_bytes=%d", scenario.nodes, scenario.revisions, len(pub), p50, p95, r50, r95, a50, a95, x50, x95, profileFiles(path)-size, cpuUsed, elapsed.Seconds(), int64(after.HeapAlloc)-int64(before.HeapAlloc), after.TotalAlloc-before.TotalAlloc, idleElapsed.Seconds(), idleUsed, countAfter-countBefore, profilePeakRSS())
		})
	}
}
