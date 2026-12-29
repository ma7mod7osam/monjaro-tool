package main

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ADB هو أي شيء ينفذ أوامر adb: البرنامج الحقيقي أو السيارة الوهمية في وضع التجربة.
type ADB interface {
	Exec(timeout time.Duration, args ...string) (string, error)
	Name() string
}

type realADB struct {
	path    string
	started bool // نحن من شغّل خادم adb، فنحن من يغلقه
}

func (r *realADB) Name() string { return r.path }
func (r *realADB) Exec(timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := exec.CommandContext(ctx, r.path, args...)
	c.WaitDelay = 2 * time.Second
	hideWindow(c)
	out, err := c.CombinedOutput()
	s := strings.TrimSpace(strings.ReplaceAll(string(out), "\r", ""))
	if ctx.Err() == context.DeadlineExceeded {
		return s, errors.New("انتهت المهلة بدون رد من السيارة")
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // خادم adb يبقى في الخلفية وهذا طبيعي
	}
	if len(args) == 1 && args[0] == "start-server" && strings.Contains(s, "daemon not running") {
		r.started = true
	}
	return s, err
}

var pkgRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z0-9_]+)+$`)

func validPkg(p string) bool { return len(p) < 200 && pkgRe.MatchString(p) }

// ---------- البحث عن adb ----------

func candidateDirs() []string {
	var d []string
	d = append(d, filepath.Join(dataDir, "platform-tools"))
	if exe, err := os.Executable(); err == nil {
		x := filepath.Dir(exe)
		d = append(d, x, filepath.Join(x, "platform-tools"))
	}
	if h, err := os.UserHomeDir(); err == nil {
		d = append(d, filepath.Join(h, "Downloads", "platform-tools"), filepath.Join(h, "Downloads", "platform-tools-latest-windows", "platform-tools"))
		d = append(d, filepath.Join(h, "AppData", "Local", "Android", "Sdk", "platform-tools"))
	}
	return append(d, `C:\platform-tools`)
}

func findADB() string {
	for _, d := range candidateDirs() {
		p := filepath.Join(d, adbName)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath(adbName); err == nil {
		if a, err := filepath.Abs(p); err == nil {
			return a
		}
	}
	return ""
}

// installPlatformTools يفك ملف platform-tools الذي نزّله المستخدم من موقع Google.
func installPlatformTools(zipPath string) error {
	z, err := zip.OpenReader(zipPath)
	if err != nil {
		return errors.New("الملف ليس zip سليمًا")
	}
	defer z.Close()
	need := map[string]bool{"adb.exe": false, "AdbWinApi.dll": false, "AdbWinUsbApi.dll": false}
	dst := filepath.Join(dataDir, "platform-tools")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for _, f := range z.File {
		name := strings.TrimPrefix(f.Name, "platform-tools/")
		if _, ok := need[name]; !ok && name != "NOTICE.txt" && name != "libwinpthread-1.dll" {
			continue // لا نأخذ إلا الملفات المعروفة بالاسم
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		w, err := os.Create(filepath.Join(dst, name))
		if err != nil {
			r.Close()
			return err
		}
		_, err = io.Copy(w, io.LimitReader(r, 64<<20))
		r.Close()
		w.Close()
		if err != nil {
			return err
		}
		need[name] = true
	}
	for n, ok := range need {
		if !ok {
			return fmt.Errorf("الملف لا يحتوي على %s. تأكد أنه نسخة ويندوز من platform-tools", n)
		}
	}
	return nil
}

// ---------- الجهاز ----------

type Device struct {
	Serial   string   `json:"serial"`
	Status   string   `json:"status"` // ok, none, unauthorized, offline, wrong, many, noadb, error
	Message  string   `json:"message"`
	Model    string   `json:"model"`
	Brand    string   `json:"brand"`
	Firmware string   `json:"firmware"`
	Android  string   `json:"android"`
	SDK      int      `json:"sdk"`
	Build    string   `json:"build"`
	ABIs     []string `json:"abis"`
	WifiOff  string   `json:"wifiIpcp"`
	Match    string   `json:"match"` // same, near, other
	Apps     []App    `json:"apps"`
}

type App struct {
	Package string `json:"package"`
	Name    string `json:"name"`
	Code    string `json:"code"`
}

func (d *Device) sh(a ADB, cmd string) (string, error) {
	return a.Exec(25*time.Second, "-s", d.Serial, "shell", cmd)
}

func (d *Device) prop(a ADB, k string) string {
	s, err := d.sh(a, "getprop "+k)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

const wantModel = "KX11"

var fwRe = regexp.MustCompile(`^\d\d\.\d\d\.\d\d\.(\d{5})\.`)

func fwFamily(fw string) string {
	m := fwRe.FindStringSubmatch(fw)
	if m == nil {
		return ""
	}
	return m[1][:2]
}

func detect(a ADB, withApps bool) *Device {
	if a == nil {
		return &Device{Status: "noadb", Message: "أداة ADB غير موجودة على هذا الكمبيوتر"}
	}
	if out, err := a.Exec(20*time.Second, "start-server"); err != nil {
		return &Device{Status: "error", Message: "تعذّر تشغيل ADB: " + firstLine(out, err)}
	}
	out, err := a.Exec(15*time.Second, "devices")
	if err != nil {
		return &Device{Status: "error", Message: "تعذّر قراءة الأجهزة: " + firstLine(out, err)}
	}
	var ok []string
	bad := ""
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 || strings.HasPrefix(l, "*") || strings.HasPrefix(l, "List of") {
			continue
		}
		switch f[1] {
		case "device":
			ok = append(ok, f[0])
		case "unauthorized":
			bad = "unauthorized"
		default:
			if bad == "" {
				bad = "offline"
			}
		}
	}
	if len(ok) == 0 {
		switch bad {
		case "unauthorized":
			return &Device{Status: "unauthorized", Message: "وافق على رسالة «السماح بتصحيح USB» على شاشة السيارة"}
		case "offline":
			return &Device{Status: "offline", Message: "السيارة متصلة لكنها لا ترد. افصل السلك وأعد توصيله"}
		}
		return &Device{Status: "none", Message: "لا توجد سيارة متصلة"}
	}
	var cars []*Device
	var last *Device
	for _, s := range ok {
		d := &Device{Serial: s}
		d.Model = d.prop(a, "ro.product.model")
		d.Brand = d.prop(a, "ro.product.brand")
		last = d
		if d.Model == wantModel {
			cars = append(cars, d)
		}
	}
	if len(cars) > 1 {
		return &Device{Status: "many", Message: "أكثر من سيارة متصلة. اترك واحدة فقط"}
	}
	if len(cars) == 0 {
		last.Status = "wrong"
		last.Message = fmt.Sprintf("الجهاز المتصل (%s) ليس شاشة مونجارو KX11، لذلك لن أنفذ عليه أي شيء", strings.TrimSpace(last.Brand+" "+last.Model))
		return last
	}
	d := cars[0]
	d.Status, d.Message = "ok", "السيارة متصلة"
	d.Firmware = d.prop(a, "ro.build.display.id")
	d.Android = d.prop(a, "ro.build.version.release")
	fmt.Sscanf(d.prop(a, "ro.build.version.sdk"), "%d", &d.SDK)
	d.Build = d.prop(a, "ro.build.type")
	for _, x := range strings.Split(d.prop(a, "ro.product.cpu.abilist"), ",") {
		if x != "" {
			d.ABIs = append(d.ABIs, x)
		}
	}
	d.WifiOff = d.prop(a, "persist.service.wifi.ipcp")
	switch {
	case d.Firmware == "" || !strings.HasPrefix(d.Android, "9"):
		d.Match = "other"
	case d.Firmware == provenFirmware:
		d.Match = "same"
	case strings.HasPrefix(d.Firmware, "20.24.10.") && fwFamily(d.Firmware) == "23":
		d.Match = "near"
	default:
		d.Match = "other"
	}
	if withApps {
		s, err := d.sh(a, "pm list packages -3 --show-versioncode")
		if err != nil || !strings.Contains(s, "package:") {
			s, err = d.sh(a, "pm list packages -3")
		}
		if err == nil {
			for _, l := range strings.Split(s, "\n") {
				p, v, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(l), "package:"), " versionCode:")
				if validPkg(p) {
					d.Apps = append(d.Apps, App{p, knownApps[p], v})
				}
			}
			sort.Slice(d.Apps, func(i, j int) bool { return d.Apps[i].Package < d.Apps[j].Package })
		}
	}
	return d
}

func firstLine(out string, err error) string {
	s := strings.TrimSpace(out)
	if i := strings.IndexByte(s, '\n'); i > 0 {
		s = s[:i]
	}
	if s == "" && err != nil {
		s = err.Error()
	}
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300])
	}
	return s
}
