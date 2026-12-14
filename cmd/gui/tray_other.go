//go:build !windows && !darwin && !linux

package main

type noopPlatformTray struct{}

func newPlatformTray() platformTray                                    { return &noopPlatformTray{} }
func activatePlatformWindow()                                          {}
func (t *noopPlatformTray) Start(trayCallbacks, trayMenuSnapshot) bool { return false }
func (t *noopPlatformTray) Update(trayMenuSnapshot)                    {}
func (t *noopPlatformTray) Stop()                                      {}
