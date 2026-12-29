// Package sim سيارة وهمية ترد على أوامر adb. تُستخدم في وضع التجربة وفي الاختبارات فقط.
package sim

import (
	"errors"
	"os"
	"strconv"
	"strings"
)

type Car struct {
	Serial   string
	State    string // device, unauthorized, offline, "" = غير متصلة
	Props    map[string]string
	Settings map[string]string // "ns/key"
	Pkgs     map[string]string // الحزمة -> مسارها
	Ops      map[string]string // "pkg op"
	Grants   map[string]bool
	White    map[string]bool
	Root     bool
	NoRoot   bool
	Locked   bool                     // المفتاح الأول ما زال شغالًا
	FailOn   string                   // جزء من أمر يفشل عمدًا
	APKPkg   func(path string) string `json:"-"`
	Log      []string
	Ver      map[string]int                  // رقم الإصدار
	Alien    map[string]bool                 // مثبت بتوقيع مختلف
	Files    map[string]string               // ملف حقيقي يُسحب بدل النص التجريبي
	Names    map[string]string               // اسم الإصدار
	APKVer   func(path string) (int, string) `json:"-"`
}

func New() *Car {
	return &Car{
		Serial: "DEMO-KX11", State: "device",
		Props: map[string]string{
			"ro.product.model": "KX11", "ro.product.brand": "GEELY",
			"ro.build.display.id": "20.24.10.23100.00000", "ro.build.version.release": "9",
			"ro.build.version.sdk": "28", "ro.build.type": "userdebug",
			"ro.product.cpu.abilist": "arm64-v8a,armeabi-v7a,armeabi", "persist.service.wifi.ipcp": "true",
		},
		Settings: map[string]string{"secure/enabled_accessibility_services": "com.geely.demo/com.geely.demo.Svc"},
		Pkgs: map[string]string{
			"com.geely.launcher":           "/system/app/Launcher/Launcher.apk",
			"de.pilablu.gpsconnector":      "/data/app/de.pilablu.gpsconnector-1/base.apk",
			"com.arlosoft.macrodroid":      "/data/app/com.arlosoft.macrodroid-1/base.apk",
			"com.maxmpz.equalizer":         "/data/app/com.maxmpz.equalizer-1/base.apk",
			"com.google.android.apps.maps": "/data/app/com.google.android.apps.maps-1/base.apk",
		},
		Ver: map[string]int{}, Alien: map[string]bool{}, Files: map[string]string{}, Names: map[string]string{},
		Ops: map[string]string{}, Grants: map[string]bool{}, White: map[string]bool{},
	}
}

var ErrExit = errors.New("exit status 1")

func (c *Car) Run(args ...string) (string, error) {
	c.Log = append(c.Log, strings.Join(args, " "))
	if len(args) == 0 {
		return "", ErrExit
	}
	if c.FailOn != "" && strings.Contains(strings.Join(args, " "), c.FailOn) {
		return "error: simulated failure", ErrExit
	}
	switch args[0] {
	case "start-server", "kill-server":
		return "", nil
	case "devices":
		s := "List of devices attached"
		if c.State != "" {
			s += "\n" + c.Serial + "\t" + c.State
		}
		return s, nil
	}
	if args[0] == "-s" {
		if len(args) < 3 || args[1] != c.Serial || c.State != "device" {
			return "error: device not found", ErrExit
		}
		args = args[2:]
	}
	switch args[0] {
	case "wait-for-device", "reboot":
		if args[0] == "reboot" {
			c.Root = false
		}
		return "", nil
	case "root":
		if c.NoRoot {
			return "adbd cannot run as root in production builds", nil
		}
		c.Root = true
		return "restarting adbd as root", nil
	case "unroot":
		c.Root = false
		return "restarting adbd as non root", nil
	case "pull":
		for p, f := range c.Files {
			if c.Pkgs[p] == args[1] {
				b, err := os.ReadFile(f)
				if err == nil {
					err = os.WriteFile(args[2], b, 0o644)
				}
				return "1 file pulled", err
			}
		}
		if err := os.WriteFile(args[2], []byte("demo backup of "+args[1]), 0o644); err != nil {
			return err.Error(), ErrExit
		}
		return "1 file pulled", nil
	case "install":
		if c.Locked {
			return "Failure [INSTALL_FAILED_VERIFICATION_FAILURE]", ErrExit
		}
		f := args[len(args)-1]
		p := ""
		if c.APKPkg != nil {
			p = c.APKPkg(f)
		}
		if p == "" { // ملف نسخة احتياطية من الوضع التجريبي
			b, _ := os.ReadFile(f)
			s := strings.TrimPrefix(string(b), "demo backup of /data/app/")
			p, _, _ = strings.Cut(s, "-1/")
			if !strings.HasPrefix(string(b), "demo backup of ") {
				return "Failure [INSTALL_PARSE_FAILED_NOT_APK]", ErrExit
			}
		}
		if c.Alien[p] {
			return "Failure [INSTALL_FAILED_UPDATE_INCOMPATIBLE: signatures do not match]", ErrExit
		}
		c.Pkgs[p] = "/data/app/" + p + "-1/base.apk"
		if c.APKVer != nil {
			if v, n := c.APKVer(f); v > 0 {
				c.Ver[p], c.Names[p], c.Files[p] = v, n, f
			}
		}
		return "Performing Streamed Install\nSuccess", nil
	case "uninstall":
		if _, ok := c.Pkgs[args[1]]; !ok {
			return "Failure [DELETE_FAILED_INTERNAL_ERROR]", ErrExit
		}
		delete(c.Pkgs, args[1])
		delete(c.Alien, args[1])
		return "Success", nil
	case "shell":
		return c.shell(strings.Join(args[1:], " "))
	}
	return "unknown command", ErrExit
}

func unq(s string) string { return strings.Trim(s, `'"`) }

func (c *Car) shell(cmd string) (string, error) {
	f := strings.Fields(cmd)
	n := len(f)
	switch {
	case cmd == "id -u":
		if c.Root {
			return "0", nil
		}
		return "2000", nil
	case f[0] == "getprop" && n == 2:
		return c.Props[f[1]], nil
	case f[0] == "setprop" && n == 3:
		if !c.Root && !strings.HasPrefix(f[1], "debug.") {
			return "setprop: failed to set property '" + f[1] + "'", ErrExit
		}
		c.Props[f[1]] = unq(f[2])
		return "", nil
	case f[0] == "settings" && n >= 4:
		k := f[2] + "/" + f[3]
		switch f[1] {
		case "get":
			if v, ok := c.Settings[k]; ok {
				return v, nil
			}
			return "null", nil
		case "put":
			c.Settings[k] = unq(strings.Join(f[4:], " "))
			return "", nil
		case "delete":
			delete(c.Settings, k)
			return "Deleted 1 rows", nil
		}
	case f[0] == "pm" && f[1] == "path":
		if p, ok := c.Pkgs[f[2]]; ok {
			return "package:" + p, nil
		}
		return "", ErrExit
	case strings.HasPrefix(cmd, "pm list packages -3"):
		var l []string
		for p, path := range c.Pkgs {
			if strings.HasPrefix(path, "/data/app/") {
				v := ""
				if strings.HasSuffix(cmd, "--show-versioncode") {
					v = " versionCode:" + strconv.Itoa(max(c.Ver[p], 1))
				}
				l = append(l, "package:"+p+v)
			}
		}
		return strings.Join(l, "\n"), nil
	case f[0] == "pm" && (f[1] == "grant" || f[1] == "revoke") && n == 4:
		c.Grants[f[2]+" "+f[3]] = f[1] == "grant"
		return "", nil
	case strings.HasPrefix(cmd, "dumpsys package "):
		s := ""
		if _, ok := c.Pkgs[f[2]]; ok {
			v := strconv.Itoa(max(c.Ver[f[2]], 1))
			s = "    versionCode=" + v + " minSdk=21 targetSdk=28\n    versionName="
			if n := c.Names[f[2]]; n != "" {
				s += n + "\n"
			} else {
				s += v + ".0\n"
			}
		}
		for k, v := range c.Grants {
			if p := strings.Fields(k); p[0] == f[2] && v {
				s += "      " + p[1] + ": granted=true\n"
			}
		}
		return s, nil
	case cmd == "dumpsys deviceidle whitelist":
		s := "system,com.geely.launcher,1000"
		for p, v := range c.White {
			if v {
				s += "\nuser," + p + ",10100"
			}
		}
		return s, nil
	case strings.HasPrefix(cmd, "dumpsys deviceidle whitelist "):
		c.White[f[3][1:]] = f[3][0] == '+'
		return "Added: " + f[3][1:], nil
	case f[0] == "appops" && f[1] == "get" && n == 4:
		if v, ok := c.Ops[f[2]+" "+f[3]]; ok && v != "default" {
			return strings.TrimPrefix(f[3], "android:") + ": " + v + "; time=+1m ago", nil
		}
		return "No operations.", nil
	case f[0] == "appops" && f[1] == "set" && n == 5:
		c.Ops[f[2]+" "+f[3]] = f[4]
		return "", nil
	case strings.HasPrefix(cmd, "cmd package compile "):
		if _, ok := c.Pkgs[f[n-1]]; !ok {
			return "Failure: package not found", ErrExit
		}
		return "Success", nil
	case f[0] == "am" || f[0] == "monkey":
		return "Starting: Intent", nil
	}
	return "/system/bin/sh: " + f[0] + ": not found", ErrExit
}
