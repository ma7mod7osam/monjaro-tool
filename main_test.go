package main

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"monjaro/sim"
)

type rig struct {
	t   *testing.T
	s   *Server
	car *sim.Car
	h   http.Handler
}

type fakeADB struct{ c *sim.Car }

func (f fakeADB) Name() string                                      { return "fake" }
func (f fakeADB) Exec(_ time.Duration, a ...string) (string, error) { return f.c.Run(a...) }

func newRig(t *testing.T) *rig {
	rootDelay = 0
	dataDir = t.TempDir()
	c := newDemoCar().car
	c.Pkgs["org.broeuschmeul.android.gps.usb.provider"] = "/data/app/x-1/base.apk"
	s := &Server{apks: map[string]*APKInfo{}, token: "tok", real: fakeADB{c}, lib: openLibrary(dataDir), owners: map[string]string{}}
	return &rig{t, s, c, s.handler(1234)}
}

func (r *rig) call(path string, body any) (int, map[string]any) {
	m, rd := "GET", io.Reader(nil)
	if body != nil {
		b, _ := json.Marshal(body)
		m, rd = "POST", strings.NewReader(string(b))
	}
	q := httptest.NewRequest(m, "http://127.0.0.1:1234/api/"+path, rd)
	q.Header.Set("X-Token", "tok")
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, q)
	var v any
	json.Unmarshal(w.Body.Bytes(), &v)
	o, _ := v.(map[string]any)
	return w.Code, o
}

func (r *rig) wait() Job {
	for i := 0; i < 500; i++ {
		r.s.mu.Lock()
		j := r.s.job
		r.s.mu.Unlock()
		if !j.Running {
			return j
		}
		time.Sleep(5 * time.Millisecond)
	}
	r.t.Fatal("timeout")
	return Job{}
}

func (r *rig) run(p ...Pick) Job {
	r.t.Helper()
	code, v := r.call("run", map[string]any{"picks": p, "parked": true, "differs": true, "serial": r.car.Serial})
	if code != 200 {
		r.t.Fatal(v)
	}
	return r.wait()
}

func (r *rig) undoAll() Job {
	r.t.Helper()
	code, v := r.call("undo", map[string]any{"ID": r.s.sessions()[0].ID, "Parked": true})
	if code != 200 {
		r.t.Fatal(v)
	}
	return r.wait()
}

// حالة السيارة كاملة ما عدا سجل الأوامر
func state(c *sim.Car) string {
	x := *c
	x.Log, x.APKPkg, x.FailOn = nil, nil, ""
	ops, gr, wh := map[string]string{}, map[string]bool{}, map[string]bool{}
	for k, v := range c.Ops {
		if v != "default" {
			ops[k] = v
		}
	}
	for k, v := range c.Grants {
		if v {
			gr[k] = v
		}
	}
	for k, v := range c.White {
		if v {
			wh[k] = v
		}
	}
	x.Ops, x.Grants, x.White = ops, gr, wh
	b, _ := json.Marshal(x)
	return string(b)
}

func isWrite(l string) bool {
	for _, w := range []string{"setprop", "settings put", "settings delete", "install", "appops set", "pm grant", "pm revoke", "whitelist +", "whitelist -", "compile", "reboot", " root", "unroot"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

func fakeAPK(r *rig, pkg string) Pick {
	p := filepath.Join(dataDir, pkg+".apk")
	os.WriteFile(p, []byte("demo backup of /data/app/"+pkg+"-1/base.apk"), 0o644)
	r.s.apks[pkg] = &APKInfo{Package: pkg, Path: p, File: pkg + ".apk", SHA256: pkg, MinSDK: 21}
	return Pick{ID: "install_apk", APK: pkg}
}

var simple = []Pick{{ID: "wifi"}, {ID: "mock", Pkg: "de.pilablu.gpsconnector"}, {ID: "maps_speed", Pkg: "com.google.android.apps.maps"}, {ID: "macrodroid", Pkg: "com.arlosoft.macrodroid"}, {ID: "equalizer", Pkg: "com.maxmpz.equalizer"}, {ID: "devopts"}, {ID: "bars"}, {ID: "mock", Pkg: "org.broeuschmeul.android.gps.usb.provider"}}

func TestPreviewWritesNothing(t *testing.T) {
	r := newRig(t)
	before := state(r.car)
	code, v := r.call("plan", map[string]any{"picks": append(simple, fakeAPK(r, "a.b.c"))})
	if code != 200 || len(v["rows"].([]any)) != 9 {
		t.Fatal(code, v)
	}
	for _, l := range r.car.Log {
		if isWrite(l) {
			t.Fatal("المعاينة كتبت: ", l)
		}
	}
	if before != state(r.car) {
		t.Fatal("تغيرت السيارة")
	}
}

func TestEachFeatureRunsAndUndoes(t *testing.T) {
	r0 := newRig(t)
	for _, p := range append(simple, fakeAPK(r0, "a.b.c"), fakeAPK(r0, ohPkg)) {
		t.Run(p.ID+p.Pkg+p.APK, func(t *testing.T) {
			r := newRig(t)
			if p.APK != "" {
				fakeAPK(r, p.APK)
			}
			b := state(r.car)
			if j := r.run(p); j.Result != "ok" {
				t.Fatal(j)
			}
			if p.ID != "maps_speed" && b == state(r.car) {
				t.Fatal("لم يتغير شيء")
			}
			if j := r.undoAll(); j.Result != "ok" {
				t.Fatal(j)
			}
			if a := state(r.car); a != b {
				t.Fatalf("لم ترجع كما كانت\n%s\n%s", b, a)
			}
		})
	}
}

func TestAllTogether(t *testing.T) {
	r := newRig(t)
	b := state(r.car)
	if j := r.run(append(simple, fakeAPK(r, "a.b.c"))...); j.Result != "ok" || !j.Reboot {
		t.Fatal(j)
	}
	if v := r.car.Settings["secure/enabled_accessibility_services"]; !strings.HasPrefix(v, "com.geely.demo/com.geely.demo.Svc:") {
		t.Fatal("مسح صلاحية موجودة: ", v)
	}
	if r.car.Root {
		t.Fatal("بقي root")
	}
	r.car.Log = nil
	if j := r.run(simple[:1]...); j.Result != "ok" { // موجود من قبل
		t.Fatal(j)
	}
	for _, l := range r.car.Log {
		if isWrite(l) {
			t.Fatal("كتب شيئًا موجودًا: ", l)
		}
	}
	os.RemoveAll(r.s.sessions()[0].path[:len(r.s.sessions()[0].path)-len("session.json")])
	if j := r.undoAll(); j.Result != "ok" || state(r.car) != b {
		t.Fatal(j, state(r.car))
	}
}

func TestReplaceKeepsBackup(t *testing.T) {
	r := newRig(t)
	p := fakeAPK(r, "de.pilablu.gpsconnector")
	r.run(p)
	c := r.s.sessions()[0].Changes[0]
	if !c.HadBefore || c.Backup == "" {
		t.Fatal(c)
	}
	if _, err := os.Stat(c.Backup); err != nil {
		t.Fatal(err)
	}
	if j := r.undoAll(); j.Result != "ok" || r.car.Pkgs["de.pilablu.gpsconnector"] == "" {
		t.Fatal(j)
	}
}

func TestUninstallAndSystemApp(t *testing.T) {
	r := newRig(t)
	b := state(r.car)
	r.call("uninstall", map[string]any{"Pkg": "com.geely.launcher", "Parked": true})
	if j := r.wait(); j.Result != "failed" || state(r.car) != b {
		t.Fatal("حذف تطبيق نظام", j)
	}
	r.call("uninstall", map[string]any{"Pkg": "com.maxmpz.equalizer", "Parked": true})
	if j := r.wait(); j.Result != "ok" || r.car.Pkgs["com.maxmpz.equalizer"] != "" {
		t.Fatal(j)
	}
	if j := r.undoAll(); j.Result != "ok" || state(r.car) != b {
		t.Fatal(j)
	}
	if code, _ := r.call("uninstall", map[string]any{"Pkg": "a.b;reboot", "Parked": true}); code != 400 {
		t.Fatal("قبل اسمًا خطرًا")
	}
}

func TestFailures(t *testing.T) {
	t.Run("locked", func(t *testing.T) {
		r := newRig(t)
		r.car.Locked = true
		j := r.run(fakeAPK(r, "a.b.c"))
		if j.Result != "failed" || !strings.Contains(strings.Join(j.Lines, "\n"), "المفتاح الأول") {
			t.Fatal(j)
		}
	})
	t.Run("noroot", func(t *testing.T) {
		r := newRig(t)
		r.car.NoRoot = true
		b := state(r.car)
		if j := r.run(Pick{ID: "wifi"}); j.Result != "failed" || state(r.car) != b {
			t.Fatal(j)
		}
	})
	t.Run("half", func(t *testing.T) {
		r := newRig(t)
		b := state(r.car)
		r.car.FailOn = "UIInteractionAccessibilityService"
		if j := r.run(simple[3], simple[5]); j.Result != "partial" {
			t.Fatal(j)
		}
		r.car.FailOn = ""
		if j := r.undoAll(); j.Result != "ok" || state(r.car) != b {
			t.Fatal(j, state(r.car))
		}
	})
	t.Run("compile", func(t *testing.T) {
		r := newRig(t)
		r.car.FailOn = "compile -m"
		r.run(simple[2])
		r.car.FailOn, r.car.Log = "", nil
		r.undoAll()
		if !strings.Contains(strings.Join(r.car.Log, "\n"), "compile --reset") {
			t.Fatal(r.car.Log)
		}
	})
	t.Run("lost", func(t *testing.T) {
		r := newRig(t)
		r.s.real = &trip{c: r.car, on: "settings put global development", do: func() { r.car.State = "" }}
		j := r.run(Pick{ID: "devopts"}, Pick{ID: "bars"})
		if j.Result != "failed" || r.car.Settings["global/policy_control"] != "" || !strings.Contains(strings.Join(j.Lines, "\n"), "انقطع") {
			t.Fatal(j)
		}
	})
	t.Run("swapped", func(t *testing.T) {
		r := newRig(t)
		r.s.real = &trip{c: r.car, on: "settings put global development", do: func() { r.car.Props["ro.build.display.id"] = "x" }}
		if j := r.run(Pick{ID: "devopts"}, Pick{ID: "bars"}); j.Result != "failed" || r.car.Settings["global/policy_control"] != "" {
			t.Fatal(j)
		}
	})
	t.Run("stop", func(t *testing.T) {
		r := newRig(t)
		r.s.real = &trip{c: r.car, on: "settings put global development", do: func() { r.s.mu.Lock(); r.s.stop = true; r.s.mu.Unlock() }}
		if j := r.run(Pick{ID: "devopts"}, Pick{ID: "bars"}); j.Result != "stopped" || r.car.Settings["global/policy_control"] != "" {
			t.Fatal(j)
		}
	})
	t.Run("changed-since", func(t *testing.T) {
		r := newRig(t)
		r.run(Pick{ID: "bars"})
		r.car.Settings["global/policy_control"] = "mine"
		if j := r.undoAll(); j.Result != "partial" || r.car.Settings["global/policy_control"] != "mine" {
			t.Fatal(j)
		}
	})
}

// trip ينفذ شيئًا بعد أمر معين، مثل فصل السلك
type trip struct {
	c  *sim.Car
	on string
	do func()
}

func (f *trip) Name() string { return "trip" }
func (f *trip) Exec(_ time.Duration, a ...string) (string, error) {
	o, e := f.c.Run(a...)
	if strings.Contains(strings.Join(a, " "), f.on) {
		f.do()
	}
	return o, e
}

func TestGates(t *testing.T) {
	r := newRig(t)
	p := []Pick{{ID: "wifi"}}
	no := func(want string, body map[string]any) {
		t.Helper()
		if code, v := r.call("run", body); code != 400 || !strings.Contains(fmt.Sprint(v["error"]), want) {
			t.Fatal(code, v)
		}
	}
	no("P", map[string]any{"picks": p, "serial": r.car.Serial, "differs": true})
	no("يختلف", map[string]any{"picks": p, "serial": r.car.Serial, "parked": true})
	no("تغيّرت", map[string]any{"picks": p, "serial": "x", "parked": true, "differs": true})
	for m, w := range map[string]string{"SM-G991B": "ليس شاشة", "FX11": "ليس شاشة"} {
		r.car.Props["ro.product.model"] = m
		no(w, map[string]any{"picks": p, "serial": r.car.Serial, "parked": true, "differs": true})
	}
	r.car.Props["ro.product.model"] = "KX11"
	Answers{Goal: "setup", Model: "2026", Phone: "both", Has: "none", Prefer: "any"}.save()
	no("2026", map[string]any{"picks": p, "serial": r.car.Serial, "parked": true, "differs": true})
	for _, l := range r.car.Log {
		if isWrite(l) {
			t.Fatal(l)
		}
	}
}

func TestDetect(t *testing.T) {
	r := newRig(t)
	for st, w := range map[string]string{"": "none", "unauthorized": "unauthorized", "offline": "offline", "device": "ok"} {
		r.car.State = st
		if d := detect(r.s.real, true); d.Status != w {
			t.Fatal(st, d)
		}
	}
	if d := detect(nil, true); d.Status != "noadb" {
		t.Fatal(d)
	}
	r.car.State = "device"
	if d := detect(r.s.real, false); d.Match != "near" {
		t.Fatal(d.Match)
	}
}

func TestHTTPGuard(t *testing.T) {
	r := newRig(t)
	for _, c := range []struct{ host, tok string }{{"127.0.0.1:1234", "bad"}, {"evil.test", "tok"}} {
		q := httptest.NewRequest("GET", "http://"+c.host+"/api/features", nil)
		q.Header.Set("X-Token", c.tok)
		w := httptest.NewRecorder()
		r.h.ServeHTTP(w, q)
		if w.Code != 403 {
			t.Fatal(c, w.Code)
		}
	}
}

func TestRealAPK(t *testing.T) {
	if ohAPK == "" {
		t.Skip()
	}
	i, err := readAPK(ohAPK)
	if os.IsNotExist(err) || (err != nil && i == nil && !fileExists(ohAPK)) {
		t.Skip()
	}
	if err != nil || i.Package != ohPkg || i.SHA256 != appByID("openheadunit").Tried.SHA || i.MinSDK > 28 {
		t.Fatal(i, err)
	}
	if err := checkAPK(&Device{SDK: 28, ABIs: []string{"arm64-v8a"}}, i); err != nil {
		t.Fatal(err)
	}
	if err := checkAPK(&Device{SDK: 5}, i); err == nil {
		t.Fatal("قبل تطبيقًا لا يناسب")
	}
}

// ملف Open Headunit 4.0.0 الأصلي، اختياري لاختبار قراءة APK حقيقي
var ohAPK = os.Getenv("OH_APK")

func fileExists(p string) bool { _, e := os.Stat(p); return e == nil }

func TestPlatformTools(t *testing.T) {
	dataDir = t.TempDir()
	mk := func(names ...string) string {
		p := filepath.Join(dataDir, "x.zip")
		f, _ := os.Create(p)
		z := zip.NewWriter(f)
		for _, n := range names {
			w, _ := z.Create(n)
			w.Write([]byte("x"))
		}
		z.Close()
		f.Close()
		return p
	}
	if installPlatformTools(mk("platform-tools/adb")) == nil {
		t.Fatal("قبل نسخة لينكس")
	}
	if err := installPlatformTools(mk("platform-tools/adb.exe", "platform-tools/AdbWinApi.dll", "platform-tools/AdbWinUsbApi.dll", "platform-tools/../../evil.exe", "platform-tools/fastboot.exe")); err != nil {
		t.Fatal(err)
	}
	m, _ := filepath.Glob(filepath.Join(dataDir, "platform-tools", "*"))
	if len(m) != 3 {
		t.Fatal(m)
	}
}

// كل تركيبة إجابات ممكنة لازم تعطي خطة مفهومة وصحيحة
func TestAdviceAllAnswers(t *testing.T) {
	dataDir = t.TempDir()
	ids := map[string]bool{}
	for _, f := range features {
		ids[f.ID] = true
	}
	for _, l := range extraEntries {
		for _, n := range l {
			if entry(n) == nil {
				t.Fatal("ناقص: ", n)
			}
		}
	}
	n := 0
	for _, m := range []string{"2023", "2024", "2025", "2026", "unknown"} {
		for _, p := range []string{"android", "iphone", "both"} {
			for _, h := range []string{"none", "dongle", "carbit", "box", "other"} {
				for _, w := range []string{"without", "with", "any"} {
					for _, f := range []string{"", "yes", "no", "unknown"} {
						for _, x := range [][]string{nil, {"cluster", "maps", "steering"}} {
							a := Answers{"setup", m, p, h, w, f, x}
							r := advise(a)
							n++
							if !r.Ready || r.Headline == "" || len(r.Fits) == 0 || len(r.Best)+len(r.Others) == 0 {
								t.Fatal(a, r)
							}
							if (m == "2026") == r.Runs || (m == "2026" && len(r.Picks)+len(r.Features) > 0) {
								t.Fatal("2026: ", a, r)
							}
							for _, id := range append(append([]string{}, r.Picks...), r.Features...) {
								if !ids[id] {
									t.Fatal("ميزة غير موجودة ", id)
								}
							}
							seen := map[string]bool{}
							for _, s := range append(append([]Solution{}, r.Best...), r.Others...) {
								e := entry(s.Entry)
								if seen[s.Entry] {
									t.Fatal("تكرار ", s.Entry, a)
								}
								seen[s.Entry] = true
								if p != "both" && e.Phone != "" && e.Phone != p && !(h == "box" && w == "with") {
									t.Fatal("جوال خطأ ", s.Entry, a)
								}
								if (e.Years == "new") != (m == "2026") {
									t.Fatal("موديل خطأ ", s.Entry, a)
								}
							}
							if w == "without" && m != "2026" {
								for _, s := range r.Best {
									if entry(s.Entry).Needs != "" {
										t.Fatal("اقترح قطعة ", a)
									}
								}
							}
						}
					}
				}
			}
		}
	}
	a := Answers{"setup", "2024", "android", "box", "any", "no", []string{"maps"}}
	a.save()
	if !reflect.DeepEqual(loadAnswers(), a) || (Answers{Model: "1999"}).check() == nil {
		t.Fatal("حفظ الإجابات")
	}
	t.Log(n, "تركيبة")
}

func TestRestoreAndUpdate(t *testing.T) {
	t.Run("factory-values", func(t *testing.T) { // شاشة برمجها شخص بطريقة ثانية
		r := newRig(t)
		r.car.Props[wifiProp] = "false"
		r.car.Settings["global/policy_control"] = "immersive.full=*"
		r.car.Settings["global/development_settings_enabled"] = "1"
		b := state(r.car)
		p := []Pick{{ID: "remove", Pkg: "com.arlosoft.macrodroid"}, {ID: "remove", Pkg: "com.maxmpz.equalizer"}, {ID: "fac_wifi"}, {ID: "fac_dev"}, {ID: "fac_bars"}}
		if j := r.run(p...); j.Result != "ok" || !j.Reboot {
			t.Fatal(j)
		}
		if r.car.Props[wifiProp] != "true" || r.car.Pkgs["com.arlosoft.macrodroid"] != "" || r.car.Pkgs["com.maxmpz.equalizer"] != "" {
			t.Fatal(state(r.car))
		}
		for _, k := range []string{"global/policy_control", "global/development_settings_enabled"} {
			if _, ok := r.car.Settings[k]; ok {
				t.Fatal(k)
			}
		}
		if j := r.undoAll(); j.Result != "ok" || state(r.car) != b {
			t.Fatal(j, state(r.car))
		}
	})
	t.Run("undo-all-sessions", func(t *testing.T) {
		r := newRig(t)
		b := state(r.car)
		for _, p := range []Pick{{ID: "wifi"}, {ID: "devopts"}, {ID: "macrodroid", Pkg: "com.arlosoft.macrodroid"}, fakeAPK(r, "a.b.c")} {
			r.run(p)
			time.Sleep(2 * time.Millisecond)
		}
		if n := len(r.s.sessions()); n != 4 {
			t.Fatal(n)
		}
		if code, _ := r.call("undoall", map[string]any{}); code != 400 {
			t.Fatal("نفّذ بدون تأكيد الوقوف")
		}
		if code, v := r.call("undoall", map[string]any{"Parked": true}); code != 200 {
			t.Fatal(v)
		}
		if j := r.wait(); j.Result != "ok" || state(r.car) != b {
			t.Fatal(j, state(r.car))
		}
		if code, _ := r.call("undoall", map[string]any{"Parked": true}); code != 400 {
			t.Fatal("ما فيه شيء يرجعه")
		}
	})
	t.Run("alien-signature", func(t *testing.T) {
		r := newRig(t)
		p := fakeAPK(r, "de.pilablu.gpsconnector")
		r.car.Alien["de.pilablu.gpsconnector"] = true
		if j := r.run(p); j.Result != "failed" || !strings.Contains(strings.Join(j.Lines, "\n"), "احذف القديم أولًا") {
			t.Fatal(j)
		}
		p.Replace = true
		if j := r.run(p); j.Result != "ok" {
			t.Fatal(j)
		}
	})
	t.Run("compare", func(t *testing.T) {
		if !fileExists(ohAPK) {
			t.Skip()
		}
		r := newRig(t)
		i, _ := readAPK(ohAPK)
		i.File = "oh"
		r.s.apks[i.SHA256] = i
		cmp := func() Compared {
			r.car.Log = nil
			if code, v := r.call("compare", map[string]any{"APKs": []string{i.SHA256}}); code != 200 {
				t.Fatal(v)
			}
			r.wait()
			for _, l := range r.car.Log {
				if isWrite(l) {
					t.Fatal("المقارنة كتبت ", l)
				}
			}
			return r.s.compared[i.SHA256]
		}
		if c := cmp(); c.State != "missing" {
			t.Fatal(c)
		}
		r.car.Pkgs[ohPkg] = "/data/app/oh-1/base.apk"
		r.car.Files[ohPkg] = i.Path
		for v, w := range map[int]string{1: "update", int(i.VersionCode): "same", int(i.VersionCode) + 1: "older"} {
			r.car.Ver[ohPkg] = v
			if c := cmp(); c.State != w || c.Signer != "same" {
				t.Fatal(v, c)
			}
		}
		m, _ := filepath.Glob(filepath.Join(dataDir, "cmp*"))
		if len(m) != 0 {
			t.Fatal("بقي ملف مؤقت")
		}
	})
	for _, g := range []string{"update", "restore"} {
		for _, m := range []string{"2024", "2026", "unknown"} {
			if a := advise(Answers{Goal: g, Model: m}); !a.Ready || a.Goal != g || a.Runs == (m == "2026") {
				t.Fatal(g, m, a)
			}
		}
	}
}

func TestSigner(t *testing.T) {
	if fileExists(ohAPK) && len(signer(ohAPK)) != 64 {
		t.Fatal("لم تُقرأ الشهادة")
	}
	p := filepath.Join(t.TempDir(), "x")
	for _, b := range []string{"", "PK\x05\x06", strings.Repeat("PK\x05\x06\xff\xff\xff\x7f", 9)} {
		os.WriteFile(p, []byte(b), 0o644)
		if signer(p) != "" {
			t.Fatal("ملف تالف")
		}
	}
}
