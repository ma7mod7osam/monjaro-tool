package main

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed ui.html art.js img
var uiFS embed.FS

type Job struct {
	Running bool     `json:"running"`
	Kind    string   `json:"kind"`
	Lines   []string `json:"lines"`
	Done    int      `json:"done"`
	Total   int      `json:"total"`
	Result  string   `json:"result"` // ok, partial, failed, stopped
	Reboot  bool     `json:"reboot"`
	After   []string `json:"after"`
	Figs    []string `json:"figs"`   // صور الخطوات الباقية على المستخدم
	Opens   []Play   `json:"opens"`  // تطبيقات ثُبّتت وتنفتح على الشاشة بضغطة
	Phones  []*Phone `json:"phones"` // ما يحتاجه الجوال
	Bytes   int64    `json:"bytes"`
	OfBytes int64    `json:"ofBytes"`
}

type Server struct {
	mu        sync.Mutex
	real      ADB
	demo      *demoCar
	useDemo   bool
	job       Job
	stop      bool
	busy      bool
	apks      map[string]*APKInfo
	last      time.Time
	compared  map[string]Compared
	lib       *Library
	updates   []UpdateRow
	conflicts []Conflict
	owners    map[string]string
	token     string
	logF      *os.File
}

var dataDir string

func (s *Server) adb() ADB {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.useDemo {
		return s.demo
	}
	if s.real == nil {
		if p := findADB(); p != "" {
			s.real = &realADB{path: p}
		} else {
			return nil
		}
	}
	return s.real
}

func (s *Server) logln(l string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	line := time.Now().Format("15:04:05") + "  " + l
	s.job.Lines = append(s.job.Lines, line)
	if s.logF != nil {
		fmt.Fprintln(s.logF, time.Now().Format("2006-01-02 ")+line)
	}
}

func (s *Server) stopped() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.stop }

// start يحجز التنفيذ: عملية واحدة فقط في كل وقت.
func (s *Server) start(kind string, total int, f func() (string, bool, []string)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy {
		return errors.New("فيه عملية شغالة الآن")
	}
	s.busy, s.stop = true, false
	s.job = Job{Running: true, Kind: kind, Total: total}
	go func() {
		res, reboot, after := "failed", false, []string(nil)
		func() {
			defer func() {
				if r := recover(); r != nil {
					s.logln(fmt.Sprint("خطأ داخلي، توقفت: ", r))
				}
			}()
			res, reboot, after = f()
		}()
		s.mu.Lock()
		s.job.Running, s.job.Result, s.job.Reboot, s.job.After = false, res, reboot, after
		s.busy = false
		s.mu.Unlock()
	}()
	return nil
}

type Pick struct {
	ID      string `json:"id"`
	Pkg     string `json:"pkg"`
	APK     string `json:"apk"`     // sha256 لملف رُفع سابقًا
	Replace bool   `json:"replace"` // احذف المثبت أولًا لأن توقيعه مختلف
	Ver     string `json:"ver"`     // latest = الأحدث حتى لو لم يُجرّب
}

type planned struct {
	f    *Feature
	ops  []Op
	note string
}

func (s *Server) plan(d *Device, picks []Pick) ([]planned, error) {
	if loadAnswers().Model == "2026" {
		return nil, errors.New(no2026)
	}
	if len(picks) == 0 {
		return nil, errors.New("ما اخترت أي ميزة")
	}
	picks = expand(picks)
	var out []planned
	installs := map[string]bool{}
	for i := range features { // الترتيب ثابت من القائمة وليس من ترتيب الاختيار
		f := &features[i]
		for _, p := range picks {
			if p.ID != f.ID {
				continue
			}
			var apk *APKInfo
			if f.Param != nil && f.Param.Kind == "apk" {
				s.mu.Lock()
				apk = s.apks[p.APK]
				s.mu.Unlock()
				if err := checkAPK(d, apk); err != nil {
					return nil, fmt.Errorf("%s: %w", f.Name, err)
				}
				if installs[apk.Package] {
					return nil, fmt.Errorf("ملف %s مكرر", apk.File)
				}
				installs[apk.Package] = true
			}
			note := ""
			if f.app != nil {
				w := f.app.which(p.Ver)
				if apk = s.have(f.app, w); apk == nil {
					return nil, fmt.Errorf("%s: لم يُنزّل بعد", f.Name)
				}
				if err := checkAPK(d, apk); err != nil {
					return nil, fmt.Errorf("%s: %w", f.Name, err)
				}
				if installs[apk.Package] {
					return nil, fmt.Errorf("%s له نفس اسم حزمة تطبيق آخر اخترته. اختر واحدًا", f.Name)
				}
				installs[apk.Package] = true
				note = f.app.triedNote(w, apk)
			}
			if f.Param != nil && f.Param.Kind == "pkg" {
				ok := false
				for _, c := range f.Param.Choices {
					ok = ok || c == p.Pkg
				}
				if !ok {
					return nil, fmt.Errorf("%s: اختر التطبيق أولًا", f.Name)
				}
			}
			if f.Param != nil && f.Param.Kind == "anypkg" && !validPkg(p.Pkg) {
				return nil, errors.New("اسم تطبيق غير صالح")
			}
			var ops []Op
			if f.app != nil {
				ops = f.app.appOps(apk)
			} else {
				var err error
				if ops, err = f.plan(d, p.Pkg, apk); err != nil {
					return nil, fmt.Errorf("%s: %w", f.Name, err)
				}
			}
			if p.Replace && apk != nil {
				ops = append([]Op{{Kind: "uninstall", Pkg: apk.Package, Desc: "حذف النسخة القديمة من " + apk.Package + " بعد حفظ ملفها"}}, ops...)
			}
			out = append(out, planned{f, ops, note})
		}
	}
	if len(out) == 0 {
		return nil, errors.New("ميزة غير معروفة")
	}
	return out, nil
}

func (s *Server) newRunner(d *Device, id string) (*runner, error) {
	sub := "backups"
	if s.useDemo {
		sub = "demo-backups"
	}
	dir := filepath.Join(dataDir, sub, id)
	return &runner{a: s.adb(), d: d, log: s.logln, dir: dir}, os.MkdirAll(dir, 0o755)
}

func (ss *Session) save() error {
	b, err := json.MarshalIndent(ss, "", "  ")
	if err != nil {
		return err
	}
	t := ss.path + ".tmp"
	if err := os.WriteFile(t, b, 0o644); err != nil {
		return err
	}
	return os.Rename(t, ss.path)
}

func (s *Server) sessions() []*Session {
	sub := "backups"
	if s.useDemo {
		sub = "demo-backups"
	}
	m, _ := filepath.Glob(filepath.Join(dataDir, sub, "*", "session.json"))
	var out []*Session
	for _, p := range m {
		b, err := os.ReadFile(p)
		ss := &Session{}
		if err == nil && json.Unmarshal(b, ss) == nil {
			ss.path = p
			out = append(out, ss)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

func (s *Server) runPlan(d *Device, pl []planned) (string, bool, []string) {
	id := time.Now().Format("20060102-150405.000")
	id = strings.ReplaceAll(id, ".", "-")
	r, err := s.newRunner(d, id)
	if err != nil {
		s.logln("تعذّر إنشاء مجلد النسخ الاحتياطي، ولم ألمس السيارة: " + err.Error())
		return "failed", false, nil
	}
	ss := &Session{ID: id, Time: time.Now().Format("2006-01-02 15:04"), Serial: d.Serial, Firmware: d.Firmware, Demo: s.useDemo, path: filepath.Join(r.dir, "session.json")}
	if err := ss.save(); err != nil {
		s.logln("تعذّر حفظ سجل التراجع، ولم ألمس السيارة: " + err.Error())
		return "failed", false, nil
	}
	okN, badN, reboot := 0, 0, false
	var after []string
	for _, p := range pl {
		s.logln("▸ " + p.f.Name)
		good := true
		for _, op := range p.ops {
			if s.stopped() {
				s.logln("توقفت بطلبك. اللي انتهى قبل الإيقاف تقدر ترجعه من «التراجع»")
				return "stopped", reboot, after
			}
			if err := r.same(); err != nil {
				s.logln("✗ " + err.Error())
				return "failed", reboot, after
			}
			c := &Change{Op: op, Feature: p.f.Name, State: "pending"}
			if err := r.before(c); err != nil {
				s.logln("✗ " + op.Desc + ": " + err.Error())
				good = false
				break
			}
			if c.already() {
				s.logln("• " + op.Desc + ": موجود من قبل، ما غيّرت شيء")
				s.step()
				continue
			}
			if v := c.Before; v != "" {
				s.logln("  القيمة الأصلية محفوظة: " + v)
			}
			ss.Changes = append(ss.Changes, c)
			if err := ss.save(); err != nil { // السجل قبل التنفيذ دائمًا
				s.logln("✗ تعذّر حفظ سجل التراجع، فتوقفت قبل التنفيذ: " + err.Error())
				return "failed", reboot, after
			}
			for _, cmd := range op.Commands() {
				s.logln("  $ " + cmd)
			}
			if err := r.apply(c); err != nil {
				c.State, c.Note = "failed", err.Error()
				ss.save()
				s.logln("✗ " + op.Desc + ": " + err.Error())
				good = false
				break
			}
			c.State = "applied"
			ss.save()
			s.logln("✓ " + op.Desc)
			s.step()
		}
		if good {
			okN++
			reboot = reboot || p.f.Reboot
			after = append(after, p.f.After...)
			if a := p.f.app; a != nil {
				s.mu.Lock()
				if a.ID == "openheadunit" {
					s.job.Figs = append(s.job.Figs, "forget", "openapp", "aa")
				}
				s.job.Figs = append(s.job.Figs, a.Figs...)
				if !a.Part && len(a.After) > 0 || a.ID == "openheadunit" {
					s.job.Opens = append(s.job.Opens, Play{a.Name, p.ops[0].Pkg})
				}
				if a.Phone != nil {
					s.job.Phones = append(s.job.Phones, a.Phone)
				}
				s.mu.Unlock()
			}
		} else {
			badN++
			s.logln("  وقفت عند هذه الميزة وما كملت خطواتها")
		}
	}
	switch {
	case badN == 0:
		return "ok", reboot, after
	case okN == 0:
		return "failed", reboot, after
	}
	return "partial", reboot, after
}

func (s *Server) step() { s.mu.Lock(); s.job.Done++; s.mu.Unlock() }

func (s *Server) runUndo(d *Device, ss *Session) (string, bool, []string) {
	r, err := s.newRunner(d, ss.ID)
	if err != nil {
		s.logln("تعذّر فتح مجلد النسخة الاحتياطية")
		return "failed", false, nil
	}
	bad, reboot := 0, false
	for i := len(ss.Changes) - 1; i >= 0; i-- {
		c := ss.Changes[i]
		if c.State != "applied" && c.State != "pending" && c.State != "failed" {
			continue
		}
		if s.stopped() {
			s.logln("توقفت بطلبك")
			return "stopped", reboot, nil
		}
		if err := r.same(); err != nil {
			s.logln("✗ " + err.Error())
			return "failed", reboot, nil
		}
		if c.State != "applied" { // لم نتأكد أنه تم: نقارن قبل ما نلمس
			now := &Change{Op: c.Op}
			tmp := *r
			if c.Op.Kind == "install" || c.Op.Kind == "uninstall" {
				if (r.pkgPath(c.Op.Pkg) != "") == c.HadBefore {
					c.State = "undone"
					ss.save()
					s.step()
					continue
				}
			} else if c.Op.Kind == "compile" {
				// لا توجد قيمة نقارنها، والإرجاع آمن في كل الأحوال
			} else if tmp.before(now) != nil || (now.Before == c.Before && now.HadBefore == c.HadBefore) {
				c.State = "undone"
				ss.save()
				s.step()
				continue
			}
		}
		if err := r.undo(c); err != nil {
			bad++
			c.Note = err.Error()
			ss.save()
			s.logln("✗ " + c.Op.Desc + ": " + err.Error())
			s.step()
			continue
		}
		c.State = "undone"
		ss.save()
		reboot = reboot || c.Op.Kind == "prop"
		s.logln("✓ رجّعت: " + c.Op.Desc)
		s.step()
	}
	if bad > 0 {
		return "partial", reboot, nil
	}
	return "ok", reboot, nil
}

// ---------- HTTP ----------

func (s *Server) handler(port int) http.Handler {
	mux := http.NewServeMux()
	hosts := map[string]bool{fmt.Sprintf("127.0.0.1:%d", port): true}
	api := func(path string, f func(r *http.Request) (any, error)) {
		mux.HandleFunc("/api/"+path, func(w http.ResponseWriter, r *http.Request) {
			if !hosts[r.Host] || r.Header.Get("X-Token") != s.token {
				http.Error(w, "forbidden", 403)
				return
			}
			s.mu.Lock()
			s.last = time.Now()
			s.mu.Unlock()
			v, err := f(r)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			if err != nil {
				w.WriteHeader(400)
				v = map[string]string{"error": err.Error()}
			}
			json.NewEncoder(w).Encode(v)
		})
	}
	body := func(r *http.Request, v any) error {
		if r.Method != "POST" {
			return errors.New("طلب غير صالح")
		}
		return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v)
	}
	mux.HandleFunc("/img/menu.jpg", func(w http.ResponseWriter, r *http.Request) {
		if !hosts[r.Host] {
			http.Error(w, "forbidden", 403)
			return
		}
		b, _ := uiFS.ReadFile("img/menu.jpg")
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(b)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if !hosts[r.Host] || r.URL.Path != "/" || r.URL.Query().Get("t") != s.token {
			http.Error(w, "افتح البرنامج من أيقونته", 403)
			return
		}
		b, _ := uiFS.ReadFile("ui.html")
		art, _ := uiFS.ReadFile("art.js")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; img-src 'self'; frame-ancestors 'none'")
		w.Write([]byte(strings.NewReplacer("__TOKEN__", s.token, "/*__ART__*/", string(art)).Replace(string(b))))
	})
	api("ping", func(r *http.Request) (any, error) { return "ok", nil })
	api("features", func(r *http.Request) (any, error) {
		return map[string]any{"features": features, "excluded": excluded, "manual": manual, "apps": appList(), "version": version, "proven": provenFirmware, "store": fromStore(), "dataDir": dataDir}, nil
	})
	api("device", func(r *http.Request) (any, error) {
		s.mu.Lock()
		busy := s.busy
		s.mu.Unlock()
		if busy {
			return nil, errors.New("فيه عملية شغالة الآن")
		}
		d := detect(s.adb(), true)
		n := ""
		if a := s.adb(); a != nil {
			n = a.Name()
		}
		return map[string]any{"device": d, "demo": s.useDemo, "adb": n}, nil
	})
	api("demo", func(r *http.Request) (any, error) {
		var v struct{ On bool }
		if err := body(r, &v); err != nil {
			return nil, err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.busy {
			return nil, errors.New("انتظر انتهاء العملية")
		}
		s.useDemo = v.On
		if v.On {
			s.demo = newDemoCar()
		}
		return "ok", nil
	})
	upload := func(r *http.Request, dst string, max int64) (string, string, error) {
		if r.Method != "POST" {
			return "", "", errors.New("طلب غير صالح")
		}
		name := filepath.Base(strings.ReplaceAll(r.URL.Query().Get("name"), `\`, "/"))
		if err := os.MkdirAll(dst, 0o755); err != nil {
			return "", "", err
		}
		f, err := os.CreateTemp(dst, "up-*.tmp")
		if err != nil {
			return "", "", err
		}
		n, err := io.Copy(f, io.LimitReader(r.Body, max+1))
		f.Close()
		if err != nil || n > max || n == 0 {
			os.Remove(f.Name())
			return "", "", errors.New("تعذّرت قراءة الملف أو حجمه كبير")
		}
		return f.Name(), name, nil
	}
	api("adbzip", func(r *http.Request) (any, error) {
		p, _, err := upload(r, filepath.Join(dataDir, "tmp"), 200<<20)
		if err != nil {
			return nil, err
		}
		defer os.Remove(p)
		if err := installPlatformTools(p); err != nil {
			return nil, err
		}
		s.mu.Lock()
		s.real = nil
		s.mu.Unlock()
		return "ok", nil
	})
	keep := func(p, name string) (*APKInfo, error) {
		info, err := readAPK(p)
		if err != nil {
			os.Remove(p)
			return nil, err
		}
		dst := filepath.Join(dataDir, "apk", info.Package+"-"+info.SHA256[:12]+".apk")
		if err := os.Rename(p, dst); err != nil {
			os.Remove(p)
			return nil, err
		}
		info.Path, info.File = dst, name
		s.mu.Lock()
		s.apks[info.SHA256] = info
		s.mu.Unlock()
		return info, nil
	}
	api("apk", func(r *http.Request) (any, error) {
		p, name, err := upload(r, filepath.Join(dataDir, "apk"), 1<<30)
		if err != nil {
			return nil, err
		}
		return keep(p, name)
	})
	api("adbget", func(r *http.Request) (any, error) {
		var v struct{ Agree bool }
		if err := body(r, &v); err != nil {
			return nil, err
		}
		if !v.Agree {
			return nil, errors.New("وافق على شروط قوقل أولًا")
		}
		return "ok", s.start("adb", 1, func() (string, bool, []string) {
			s.logln("▸ وافقت على شروط قوقل. أنزّل platform-tools من dl.google.com")
			t := filepath.Join(dataDir, "tmp", "platform-tools.tmp")
			defer os.Remove(t)
			err := download(adbURL, t, false, 200<<20, s.progress)
			if err == nil {
				err = installPlatformTools(t)
			}
			if err != nil {
				s.logln("✗ " + err.Error())
				return "failed", false, nil
			}
			s.mu.Lock()
			s.real = nil
			s.mu.Unlock()
			s.logln("✓ الأداة جاهزة")
			s.step()
			return "ok", false, nil
		})
	})
	api("prepare", func(r *http.Request) (any, error) {
		var v struct{ Picks []Pick }
		if err := body(r, &v); err != nil {
			return nil, err
		}
		p := expand(v.Picks)
		n := 0
		for _, x := range p {
			if f := feature(x.ID); f != nil && f.app != nil {
				n++
			}
		}
		return "ok", s.start("prepare", n, func() (string, bool, []string) { return s.prepare(p) })
	})
	api("conflicts", func(r *http.Request) (any, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.conflicts, nil })
	api("checkupdates", func(r *http.Request) (any, error) {
		if r.Method != "POST" {
			return nil, errors.New("طلب غير صالح")
		}
		return "ok", s.start("updates", len(apps)+1, s.checkUpdates)
	})
	api("updates", func(r *http.Request) (any, error) {
		s.mu.Lock()
		rows := s.updates
		s.mu.Unlock()
		return map[string]any{"rows": rows}, nil
	})
	api("self", func(r *http.Request) (any, error) {
		x := s.checkSelf(false)
		return map[string]any{"current": version, "latest": x.Ver, "url": x.URL, "date": x.Date, "err": x.Err, "store": fromStore(), "update": x.Ver != "" && cmpVer(x.Ver, version) > 0}, nil
	})
	api("openapp", func(r *http.Request) (any, error) {
		var v struct{ Pkg string }
		if err := body(r, &v); err != nil {
			return nil, err
		}
		if !validPkg(v.Pkg) {
			return nil, errors.New("اسم تطبيق غير صالح")
		}
		return "ok", s.screen("monkey -p " + v.Pkg + " -c android.intent.category.LAUNCHER 1")
	})
	api("market", func(r *http.Request) (any, error) { // يفتح صفحة التطبيق الأصلي في متجر Aurora على الشاشة
		var v struct{ Pkg string }
		if err := body(r, &v); err != nil {
			return nil, err
		}
		ok := false
		for i := range manual {
			for _, p := range manual[i].Play {
				ok = ok || p.Pkg == v.Pkg
			}
		}
		if !ok {
			return nil, errors.New("تطبيق غير معروف")
		}
		d := detect(s.adb(), false)
		if d.Status != "ok" {
			return nil, errors.New(d.Message)
		}
		if (&runner{a: s.adb(), d: d}).pkgPath("com.aurora.store") == "" {
			return nil, errors.New("ثبّت متجر Aurora أولًا. اختره من قسم المتاجر والملفات، والبرنامج يثبّته")
		}
		return "ok", s.screen("am start -a android.intent.action.VIEW -d market://details?id=" + v.Pkg + " -p com.aurora.store")
	})
	api("answers", func(r *http.Request) (any, error) {
		if r.Method == "GET" {
			a := loadAnswers()
			return map[string]any{"answers": a, "advice": advise(a)}, nil
		}
		var a Answers
		if err := body(r, &a); err != nil {
			return nil, err
		}
		if err := a.check(); err != nil {
			return nil, err
		}
		if err := a.save(); err != nil {
			return nil, errors.New("تعذّر حفظ إجاباتك")
		}
		return map[string]any{"answers": a, "advice": advise(a)}, nil
	})
	type req struct {
		Picks   []Pick `json:"picks"`
		Parked  bool   `json:"parked"`
		Differs bool   `json:"differs"`
		Serial  string `json:"serial"`
	}
	api("plan", func(r *http.Request) (any, error) {
		var v req
		if err := body(r, &v); err != nil {
			return nil, err
		}
		d := detect(s.adb(), false)
		if d.Status != "ok" {
			return nil, errors.New(d.Message)
		}
		pl, err := s.plan(d, v.Picks)
		if err != nil {
			return nil, err
		}
		type row struct {
			Name     string   `json:"name"`
			Risk     string   `json:"risk"`
			Risks    string   `json:"risks"`
			Undo     string   `json:"undo"`
			Steps    []string `json:"steps"`
			Commands []string `json:"commands"`
			Differs  bool     `json:"differs"`
			Note     string   `json:"note"`
		}
		var rows []row
		for _, p := range pl {
			x := row{Name: p.f.Name, Risk: p.f.Risk, Risks: p.f.Risks, Undo: p.f.Undo, Differs: p.f.Strict && d.Match != "same", Note: p.note}
			for _, o := range p.ops {
				x.Steps = append(x.Steps, o.Desc)
				x.Commands = append(x.Commands, o.Commands()...)
			}
			rows = append(rows, x)
		}
		return map[string]any{"rows": rows, "device": d}, nil
	})
	api("run", func(r *http.Request) (any, error) {
		var v req
		if err := body(r, &v); err != nil {
			return nil, err
		}
		if !v.Parked {
			return nil, errors.New("أكّد أولًا أن السيارة واقفة على P")
		}
		d := detect(s.adb(), false)
		if d.Status != "ok" {
			return nil, errors.New(d.Message)
		}
		if d.Serial != v.Serial {
			return nil, errors.New("تغيّرت السيارة المتصلة بعد المعاينة. اعمل معاينة جديدة")
		}
		pl, err := s.plan(d, v.Picks)
		if err != nil {
			return nil, err
		}
		n := 0
		for _, p := range pl {
			n += len(p.ops)
			if p.f.Strict && d.Match != "same" && !v.Differs {
				return nil, errors.New("إصدار شاشتك يختلف عن الإصدار المجرّب. وافق على ذلك في المعاينة")
			}
		}
		return "ok", s.start("run", n, func() (string, bool, []string) { return s.runPlan(d, pl) })
	})
	api("uninstall", func(r *http.Request) (any, error) {
		var v struct {
			Pkg    string
			Parked bool
		}
		if err := body(r, &v); err != nil {
			return nil, err
		}
		if !v.Parked {
			return nil, errors.New("أكّد أولًا أن السيارة واقفة على P")
		}
		if !validPkg(v.Pkg) {
			return nil, errors.New("اسم تطبيق غير صالح")
		}
		d := detect(s.adb(), false)
		if d.Status != "ok" {
			return nil, errors.New(d.Message)
		}
		name := knownApps[v.Pkg]
		if name == "" {
			name = v.Pkg
		}
		f := &Feature{Name: "حذف " + name}
		op := Op{Kind: "uninstall", Pkg: v.Pkg, Desc: "حذف " + name + " بعد حفظ نسخة منه"}
		return "ok", s.start("run", 1, func() (string, bool, []string) { return s.runPlan(d, []planned{{f: f, ops: []Op{op}}}) })
	})
	api("history", func(r *http.Request) (any, error) { return s.sessions(), nil })
	api("undo", func(r *http.Request) (any, error) {
		var v struct {
			ID     string
			Parked bool
		}
		if err := body(r, &v); err != nil {
			return nil, err
		}
		if !v.Parked {
			return nil, errors.New("أكّد أولًا أن السيارة واقفة على P")
		}
		for _, ss := range s.sessions() {
			if ss.ID != v.ID {
				continue
			}
			d := detect(s.adb(), false)
			if d.Status != "ok" {
				return nil, errors.New(d.Message)
			}
			if d.Serial != ss.Serial {
				return nil, errors.New("هذا السجل يخص سيارة ثانية")
			}
			x := ss
			return "ok", s.start("undo", len(ss.Changes), func() (string, bool, []string) { return s.runUndo(d, x) })
		}
		return nil, errors.New("السجل غير موجود")
	})
	api("undoall", func(r *http.Request) (any, error) {
		var v struct{ Parked bool }
		if err := body(r, &v); err != nil {
			return nil, err
		}
		if !v.Parked {
			return nil, errors.New("أكّد أولًا أن السيارة واقفة على P")
		}
		d := detect(s.adb(), false)
		if d.Status != "ok" {
			return nil, errors.New(d.Message)
		}
		var mine []*Session
		n := 0
		for _, ss := range s.sessions() { // الأحدث أولًا
			left := false
			for _, c := range ss.Changes {
				left = left || c.State != "undone"
			}
			if ss.Serial == d.Serial && left {
				mine, n = append(mine, ss), n+len(ss.Changes)
			}
		}
		if len(mine) == 0 {
			return nil, errors.New("لا يوجد شيء سواه البرنامج على هذه السيارة")
		}
		return "ok", s.start("undo", n, func() (string, bool, []string) {
			res, reboot := "ok", false
			for _, ss := range mine {
				s.logln("▸ " + ss.Time)
				x, rb, _ := s.runUndo(d, ss)
				reboot = reboot || rb
				if x == "stopped" || x == "failed" {
					return x, reboot, nil
				}
				if x != "ok" {
					res = x
				}
			}
			return res, reboot, nil
		})
	})
	api("compare", func(r *http.Request) (any, error) {
		var v struct{ APKs []string }
		if err := body(r, &v); err != nil {
			return nil, err
		}
		d := detect(s.adb(), false)
		if d.Status != "ok" {
			return nil, errors.New(d.Message)
		}
		return "ok", s.start("compare", len(v.APKs), func() (string, bool, []string) {
			out := map[string]Compared{}
			for _, h := range v.APKs {
				s.mu.Lock()
				apk := s.apks[h]
				s.mu.Unlock()
				if apk == nil {
					continue
				}
				c := s.compare(d, apk)
				out[h] = c
				s.logln("• " + apk.File + ": " + c.Text)
				s.step()
			}
			s.mu.Lock()
			s.compared = out
			s.mu.Unlock()
			return "ok", false, nil
		})
	})
	api("compared", func(r *http.Request) (any, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.compared, nil })
	open := map[string]string{
		"settings": "am start -a android.settings.SETTINGS",
		"wifi":     "am start -a android.settings.WIFI_SETTINGS",
		"apps":     "am start -a android.settings.APPLICATION_SETTINGS",
	}
	api("open", func(r *http.Request) (any, error) {
		var v struct{ What string }
		if err := body(r, &v); err != nil {
			return nil, err
		}
		cmd, ok := open[v.What]
		if !ok {
			return nil, errors.New("طلب غير معروف")
		}
		return "ok", s.screen(cmd)
	})
	api("reboot", func(r *http.Request) (any, error) {
		var v struct{ Parked bool }
		if err := body(r, &v); err != nil {
			return nil, err
		}
		if !v.Parked {
			return nil, errors.New("أكّد أولًا أن السيارة واقفة على P")
		}
		s.mu.Lock()
		busy := s.busy
		s.mu.Unlock()
		if busy {
			return nil, errors.New("انتظر انتهاء العملية")
		}
		d := detect(s.adb(), false)
		if d.Status != "ok" {
			return nil, errors.New(d.Message)
		}
		_, err := s.adb().Exec(20*time.Second, "-s", d.Serial, "reboot")
		return "ok", err
	})
	api("job", func(r *http.Request) (any, error) { s.mu.Lock(); defer s.mu.Unlock(); j := s.job; return j, nil })
	api("stop", func(r *http.Request) (any, error) { s.mu.Lock(); s.stop = true; s.mu.Unlock(); return "ok", nil })
	return mux
}

// screen يفتح شيئًا على شاشة السيارة. لا يغيّر إعدادًا.
func (s *Server) screen(cmd string) error {
	d := detect(s.adb(), false)
	if d.Status != "ok" {
		return errors.New(d.Message)
	}
	out, err := d.sh(s.adb(), cmd)
	if err != nil || strings.Contains(out, "Error") || strings.Contains(out, "No activities") {
		return errors.New("ما انفتحت على الشاشة: " + firstLine(out, err))
	}
	return nil
}

// Compared نتيجة مقارنة ملف جديد بالمثبت على الشاشة. قراءة فقط، لا تغيّر شيئًا.
type Compared struct {
	State   string `json:"state"`  // missing, update, same, older, system
	Signer  string `json:"signer"` // same, differs, unknown
	Version string `json:"version"`
	Text    string `json:"text"`
}

func (s *Server) compare(d *Device, apk *APKInfo) Compared {
	r := &runner{a: s.adb(), d: d}
	p := r.pkgPath(apk.Package)
	if p == "" {
		return Compared{State: "missing", Text: "غير مثبت على الشاشة، سيُثبّت كتطبيق جديد"}
	}
	if !strings.HasPrefix(p, "/data/app/") {
		return Compared{State: "system", Text: "تطبيق من نظام السيارة، ولن يلمسه البرنامج"}
	}
	c := Compared{Signer: "unknown"}
	var code uint64
	c.Version, code = r.installedVersion(apk.Package)
	switch {
	case code == 0 || uint64(apk.VersionCode) > code:
		c.State, c.Text = "update", "المثبت "+c.Version+"، والملف أحدث "+apk.VersionName
	case uint64(apk.VersionCode) == code:
		c.State, c.Text = "same", "نفس الإصدار المثبت "+c.Version
	default:
		c.State, c.Text = "older", "المثبت "+c.Version+" أحدث من هذا الملف "+apk.VersionName
	}
	if code == 0 {
		c.Text = "لم أقدر أقرأ الإصدار المثبت"
	}
	if t, err := os.MkdirTemp(dataDir, "cmp"); err == nil {
		defer os.RemoveAll(t)
		dst := filepath.Join(t, "old.apk")
		if _, err := r.adb(5*time.Minute, "pull", p, dst); err == nil {
			a, b := signer(dst), signer(apk.Path)
			if a != "" && b != "" {
				c.Signer = "same"
				if a != b {
					c.Signer = "differs"
					c.Text += ". موقّع من جهة مختلفة"
				}
			}
		}
	}
	return c
}

func openBrowser(u string) {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		for _, p := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles")} {
			e := filepath.Join(p, "Microsoft", "Edge", "Application", "msedge.exe")
			if _, err := os.Stat(e); err == nil {
				if exec.Command(e, "--app="+u, "--window-size=1180,860").Start() == nil {
					return
				}
			}
		}
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		c = exec.Command("xdg-open", u)
	}
	c.Start()
}

func pickDataDir() string {
	if d := packagedDir(); d != "" { // نسخة متجر مايكروسوفت: مجلد البرنامج للقراءة فقط
		if os.MkdirAll(d, 0o755) == nil {
			return d
		}
	}
	if exe, err := os.Executable(); err == nil {
		d := filepath.Join(filepath.Dir(exe), "MonjaroData")
		if os.MkdirAll(d, 0o755) == nil {
			t := filepath.Join(d, ".w")
			if os.WriteFile(t, nil, 0o644) == nil {
				os.Remove(t)
				return d
			}
		}
	}
	b, err := os.UserConfigDir()
	if err != nil {
		b = os.TempDir()
	}
	d := filepath.Join(b, "MonjaroTool")
	os.MkdirAll(d, 0o755)
	return d
}

func newToken() string { b := make([]byte, 16); rand.Read(b); return hex.EncodeToString(b) }

func listen() (net.Listener, int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, 0, err
	}
	return l, l.Addr().(*net.TCPAddr).Port, nil
}
