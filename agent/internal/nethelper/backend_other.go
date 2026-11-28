//go:build !linux

package nethelper

import (
	"context"
	"errors"
)

type unsupportedBackend struct{}

func NewPlatformBackend() Backend { return &unsupportedBackend{} }

func (u *unsupportedBackend) CheckPreexistingResources(context.Context, InterfaceSpec) error {
	return errors.New("pierops-net-helper kernel backend is supported on Linux only")
}

func (u *unsupportedBackend) ApplyFirewall(context.Context, InterfaceSpec) error {
	return errors.New("pierops-net-helper kernel backend is supported on Linux only")
}

func (u *unsupportedBackend) ApplyInterface(context.Context, InterfaceSpec, string) error {
	return errors.New("pierops-net-helper kernel backend is supported on Linux only")
}

func (u *unsupportedBackend) RemoveInterface(context.Context, string, int) error {
	return errors.New("pierops-net-helper kernel backend is supported on Linux only")
}

func (u *unsupportedBackend) RemoveFirewall(context.Context, string) error {
	return errors.New("pierops-net-helper kernel backend is supported on Linux only")
}
