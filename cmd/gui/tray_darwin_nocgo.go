//go:build darwin && !cgo

package main

type noopDarwinTray struct{}

func newPlatformTray() platformTray                                  { return &noopDarwinTray{} }
func activatePlatformWindow()                                        {}
func (t *noopDarwinTray) Start(trayCallbacks, trayMenuSnapshot) bool { return false }
func (t *noopDarwinTray) Update(trayMenuSnapshot)                    {}
func (t *noopDarwinTray) Stop()                                      {}
