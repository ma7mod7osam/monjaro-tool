package main

import (
	"sync"
	"time"

	"monjaro/sim"
)

type demoCar struct {
	mu  sync.Mutex
	car *sim.Car
}

func newDemoCar() *demoCar {
	c := sim.New()
	c.APKPkg = func(p string) string {
		if i, err := readAPK(p); err == nil {
			return i.Package
		}
		return ""
	}
	c.APKVer = func(p string) (int, string) {
		if i, err := readAPK(p); err == nil {
			return int(i.VersionCode), i.VersionName
		}
		return 0, ""
	}
	return &demoCar{car: c}
}

func (d *demoCar) Name() string { return "وضع التجربة" }
func (d *demoCar) Exec(_ time.Duration, args ...string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	time.Sleep(15 * time.Millisecond)
	return d.car.Run(args...)
}
