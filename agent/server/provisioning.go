package server

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/komari-monitor/komari-agent/internal/provisioning"
)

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
	task, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		receiver.RunSync(task, currentHubTransport(), time.Duration(m.PollSeconds)*time.Second, func() ([]string, []string) { caps := flags.ProvisioningCapabilities(); return caps, caps }, nil, func(stage string) { log.Printf("secure provisioning %s unavailable; bounded retry", stage) })
	}()
	var once sync.Once
	return func() { once.Do(func() { cancel(); <-done; receiver.Close() }) }, nil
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
