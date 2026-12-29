package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"archive/zip"
)

// ---------- صانع APK صغير: بيانات ثنائية صحيحة وكتلة توقيع بشهادة وهمية ----------

func le(n int, v uint64) []byte {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint64(b, v)
	return b[:n]
}

func axml(pkg, ver string, code, minSDK int, perms []string) []byte {
	var strs []string
	id := func(s string) uint32 {
		if i := slices.Index(strs, s); i >= 0 {
			return uint32(i)
		}
		strs = append(strs, s)
		return uint32(len(strs) - 1)
	}
	type at struct {
		n string
		s string
		v uint32
	}
	var body []byte
	tag := func(name string, as ...at) {
		var a []byte
		for _, x := range as {
			raw, typ, data := uint32(0xffffffff), byte(0x10), x.v
			if x.s != "" {
				raw, typ = id(x.s), 3
				data = raw
			}
			a = append(a, le(4, 0xffffffff)...)
			a = append(a, le(4, uint64(id(x.n)))...)
			a = append(a, le(4, uint64(raw))...)
			a = append(a, 8, 0, 0, typ)
			a = append(a, le(4, uint64(data))...)
		}
		h := append(le(4, 0xffffffff), le(4, uint64(id(name)))...)
		h = append(h, le(2, 20)...)
		h = append(h, le(2, 20)...)
		h = append(h, le(2, uint64(len(as)))...)
		h = append(h, 0, 0, 0, 0, 0, 0)
		n := 16 + len(h) + len(a)
		body = append(body, le(2, 0x0102)...)
		body = append(body, le(2, 16)...)
		body = append(body, le(4, uint64(n))...)
		body = append(body, make([]byte, 8)...)
		body = append(append(body, h...), a...)
	}
	tag("manifest", at{"versionCode", "", uint32(code)}, at{"versionName", ver, 0}, at{"package", pkg, 0})
	tag("uses-sdk", at{"minSdkVersion", "", uint32(minSDK)})
	tag("application")
	for _, p := range perms { // بعد application عمدًا: بعض التطبيقات تكتبها هكذا
		tag("uses-permission", at{"name", p, 0})
	}
	var idx, data []byte
	for _, s := range strs {
		idx = append(idx, le(4, uint64(len(data)))...)
		u := utf16.Encode([]rune(s))
		data = append(data, le(2, uint64(len(u)))...)
		for _, c := range u {
			data = append(data, le(2, uint64(c))...)
		}
		data = append(data, 0, 0)
	}
	for len(data)%4 != 0 {
		data = append(data, 0)
	}
	pool := append(le(2, 1), le(2, 28)...)
	pool = append(pool, le(4, uint64(28+len(idx)+len(data)))...)
	pool = append(pool, le(4, uint64(len(strs)))...)
	pool = append(pool, make([]byte, 8)...)
	pool = append(pool, le(4, uint64(28+len(idx)))...)
	pool = append(pool, 0, 0, 0, 0)
	pool = append(append(pool, idx...), data...)
	out := append(le(2, 3), le(2, 8)...)
	out = append(out, le(4, uint64(8+len(pool)+len(body)))...)
	return append(append(out, pool...), body...)
}

func mkAPK(pkg, ver string, code int, cert string, perms ...string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, _ := z.Create("AndroidManifest.xml")
	w.Write(axml(pkg, ver, code, 24, perms))
	w, _ = z.Create("lib/arm64-v8a/x.so")
	w.Write([]byte("x"))
	z.Close()
	raw := b.Bytes()
	e := bytes.LastIndex(raw, []byte("PK\x05\x06"))
	cd := int(binary.LittleEndian.Uint32(raw[e+16:]))
	ch := func(p ...[]byte) []byte {
		var o []byte
		for _, x := range p {
			o = append(append(o, le(4, uint64(len(x)))...), x...)
		}
		return o
	}
	v2 := ch(ch(ch(append(ch(nil), ch(ch([]byte(cert)))...))))
	pair := append(append(le(8, uint64(len(v2)+4)), le(4, 0x7109871a)...), v2...)
	size := uint64(len(pair) + 24)
	blk := append(append(append(le(8, size), pair...), le(8, size)...), "APK Sig Block 42"...)
	out := append(append(append([]byte{}, raw[:cd]...), blk...), raw[cd:]...)
	binary.LittleEndian.PutUint32(out[e+len(blk)+16:], uint32(cd+len(blk)))
	return out
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// ---------- إنترنت وهمي بنفس شكل ردود المصادر الحقيقية ----------

type net1 struct {
	srv   *httptest.Server
	files map[string][]byte           // مسار -> محتوى
	gh    map[string]map[string]any   // repo -> release
	ya    map[string][]map[string]any // مجلد -> عناصر
	limit bool                        // GitHub يرفض
	tags  map[string]string           // repo -> tag
	hits  []string
}

func fakeNet(t *testing.T) *net1 {
	n := &net1{files: map[string][]byte{}, gh: map[string]map[string]any{}, ya: map[string][]map[string]any{}, tags: map[string]string{}}
	n.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.hits = append(n.hits, r.URL.Path)
		if b, ok := n.files[r.URL.Path]; ok {
			w.Write(b)
			return
		}
		switch p := r.URL.Path; {
		case strings.HasPrefix(p, "/repos/"):
			if n.limit {
				w.WriteHeader(403)
				return
			}
			if g := n.gh[strings.TrimSuffix(strings.TrimPrefix(p, "/repos/"), "/releases/latest")]; g != nil {
				json.NewEncoder(w).Encode(g)
				return
			}
		case strings.HasSuffix(p, "/releases/latest/download/x"):
			if g := n.tags[strings.TrimSuffix(p[1:], "/releases/latest/download/x")]; g != "" {
				w.Header().Set("Location", strings.Replace(p, "latest/download/x", "download/"+g+"/x", 1))
				w.WriteHeader(302)
				return
			}
		case p == "/ya":
			if l, ok := n.ya[r.URL.Query().Get("path")]; ok {
				json.NewEncoder(w).Encode(map[string]any{"_embedded": map[string]any{"items": l}})
				return
			}
		case p == "/ya/download":
			json.NewEncoder(w).Encode(map[string]string{"href": n.srv.URL + "/f" + r.URL.Query().Get("path")})
			return
		}
		w.WriteHeader(404)
	}))
	o := []string{apiGitHub, webGitHub, apiYandex, apiFDroid, adbURL}
	apiGitHub, webGitHub, apiYandex, apiFDroid, adbURL, allowHTTP = n.srv.URL, n.srv.URL, n.srv.URL+"/ya", n.srv.URL, n.srv.URL+"/pt.zip", true
	t.Cleanup(func() {
		apiGitHub, webGitHub, apiYandex, apiFDroid, adbURL, allowHTTP = o[0], o[1], o[2], o[3], o[4], false
		n.srv.Close()
	})
	return n
}

func (n *net1) release(repo, tag, name string, b []byte) {
	p := "/" + repo + "/releases/download/" + tag + "/" + name
	n.files[p] = b
	n.gh[repo] = map[string]any{"tag_name": tag, "published_at": "2026-12-20T00:00:00Z", "html_url": n.srv.URL + "/" + repo, "assets": []any{
		map[string]any{"name": "source.zip", "browser_download_url": "x"},
		map[string]any{"name": name, "digest": "sha256:" + sum(b), "browser_download_url": n.srv.URL + p}}}
	n.tags[repo] = tag
}

func (n *net1) yandex(dir, name string, b []byte) {
	n.ya[dir] = append(n.ya[dir], map[string]any{"name": name, "type": "file", "modified": "2026-12-28T06:02:29+00:00", "sha256": sum(b)})
	n.files["/f"+dir+"/"+name] = b
}

func (n *net1) dir(p, name string) {
	n.ya[p] = append(n.ya[p], map[string]any{"name": name, "type": "dir", "modified": "2026-12-28T06:02:29+00:00"})
	if n.ya[p+"/"+name] == nil {
		n.ya[p+"/"+name] = []map[string]any{}
	}
}

const certA = "شهادة المطور"

// everything يجهز كل المصادر بتطبيقات وهمية موقّعة بشهادة معروفة.
func (n *net1) everything(t *testing.T) {
	for i, a := range apps {
		b := *a
		t.Cleanup(func() { *a = b })
		pkg, want := a.Pkg, []string{"android.permission.SYSTEM_ALERT_WINDOW", "android.permission.REQUEST_INSTALL_PACKAGES"}
		if pkg == "" {
			pkg = "test.pkg." + a.ID
		}
		if a.Signer != "" {
			a.Signer = sum([]byte(certA))
		}
		f := mkAPK(pkg, "5.0", 500+i, certA, want...)
		if a.Tried != nil {
			old := mkAPK(pkg, a.Tried.Ver, 100, certA, want...)
			n.files["/tried/"+a.ID+".apk"] = old
			a.Tried = &Tried{a.Tried.Ver, n.srv.URL + "/tried/" + a.ID + ".apk", sum(old)}
		}
		switch a.Src.Type {
		case "github":
			nm := strings.ReplaceAll(a.Src.Asset, "{v}", "5.0")
			if nm == "" {
				nm = map[string]string{"microg": "com.google.android.gms-5-hw.apk", "microgstore": "com.android.vending-5-hw.apk", "sdmaid": "eu.darken.sdmse-v5.0-FOSS-RELEASE.apk"}[a.ID]
			}
			if g := n.gh[a.Src.Repo]; g != nil { // مستودع فيه ملفان
				p := "/" + a.Src.Repo + "/2/" + nm
				n.files[p] = f
				g["assets"] = append(g["assets"].([]any), map[string]any{"name": nm, "digest": "sha256:" + sum(f), "browser_download_url": n.srv.URL + p})
				continue
			}
			n.release(a.Src.Repo, "v5.0", nm, f)
		case "yandex":
			nm := map[string]string{"mconfig": "MConfig+_v5.0.apk", "gauto": "G-Auto-v5.0.apk", "diplay": "DiPlay_5.0_G3.2.apk", "mspeed": "Mspeed_5.0.apk", "mhud": "mHUD_v.5.0.apk", "mdrive": "MD_5.0.apk",
				"mpanel": "MonjaroPanel_5.0.apk", "mhome": "MHome_5.0.apk", "msaver": "mSaver_5.0.apk", "climate": "MonjaroClimateTool_v5.0_45_prod_release.apk"}[a.ID]
			switch a.ID { // بعضهم يرتّب بمجلدات، والأحدث قد يكون فاضيًا
			case "mconfig", "mdrive", "mpanel":
				n.dir(a.Src.Path, "Old")
				n.dir(a.Src.Path, "v4")
				n.yandex(a.Src.Path+"/v4", nm, mkAPK(pkg, "4", 1, certA))
				n.dir(a.Src.Path, "v5.0")
				n.dir(a.Src.Path, "v5.1")
				n.yandex(a.Src.Path+"/v5.0", nm, f)
			default:
				n.yandex(a.Src.Path, nm, f)
			}
		case "fdroid":
			n.files["/api/v1/packages/"+a.Src.Path] = []byte(`{"suggestedVersionCode":76,"packages":[{"versionName":"9","versionCode":78},{"versionName":"5.0","versionCode":76}]}`)
			n.files["/repo/"+a.Src.Path+"_76.apk"] = f
		case "url":
			n.files["/direct/"+a.ID] = f
			a.Src.URL = n.srv.URL + "/direct/" + a.ID
		}
	}
}

func appRig(t *testing.T) (*rig, *net1) {
	r := newRig(t)
	r.car.APKPkg = func(p string) string {
		if i, err := readAPK(p); err == nil {
			return i.Package
		}
		return ""
	}
	r.car.APKVer = func(p string) (int, string) {
		if i, err := readAPK(p); err == nil {
			return int(i.VersionCode), i.VersionName
		}
		return 0, ""
	}
	delete(r.car.Pkgs, "org.broeuschmeul.android.gps.usb.provider")
	n := fakeNet(t)
	n.everything(t)
	return r, n
}

func (r *rig) prep(want string, p ...Pick) Job {
	r.t.Helper()
	if code, v := r.call("prepare", map[string]any{"picks": p}); code != 200 {
		r.t.Fatal(v)
	}
	j := r.wait()
	if j.Result != want {
		r.t.Fatal(p, j.Result, strings.Join(j.Lines, "\n"))
	}
	return j
}

// كل تطبيق: تنزيل، تحقق، تثبيت، ضبط، ثم تراجع كامل
func TestEveryAppOnePress(t *testing.T) {
	for _, a := range apps {
		if a.Part {
			continue
		}
		t.Run(a.ID, func(t *testing.T) {
			r, _ := appRig(t)
			b := state(r.car)
			p := Pick{ID: a.featureID()}
			if code, _ := r.call("plan", map[string]any{"picks": []Pick{p}}); code != 400 {
				t.Fatal("خطة بدون تنزيل")
			}
			r.car.Log = nil
			r.prep("ok", p)
			for _, l := range r.car.Log {
				if isWrite(l) {
					t.Fatal("التنزيل كتب على السيارة: ", l)
				}
			}
			if code, v := r.call("plan", map[string]any{"picks": []Pick{p}}); code != 200 || len(v["rows"].([]any)) != 1+len(a.With) {
				t.Fatal(v)
			}
			j := r.run(p)
			if j.Result != "ok" || len(j.Opens) != 1 {
				t.Fatal(j)
			}
			pkg := j.Opens[0].Pkg
			if r.car.Pkgs[pkg] == "" {
				t.Fatal("لم يُثبّت")
			}
			if a.Setup && r.car.Ops[pkg+" SYSTEM_ALERT_WINDOW"] != "allow" || !a.Setup && r.car.Ops[pkg+" SYSTEM_ALERT_WINDOW"] != "" {
				t.Fatal("أذونات", r.car.Ops)
			}
			if a.Install != (r.car.Ops[pkg+" REQUEST_INSTALL_PACKAGES"] == "allow") || a.Mock != (r.car.Ops[pkg+" "+mockOp] == "allow") {
				t.Fatal("أذونات", r.car.Ops)
			}
			if j := r.undoAll(); j.Result != "ok" {
				t.Fatal(j)
			}
			r.car.Ver, r.car.Names, r.car.Files = map[string]int{}, map[string]string{}, map[string]string{}
			if s := state(r.car); s != b {
				t.Fatal(s, "\n", b)
			}
		})
	}
}

func TestTriedAndLatest(t *testing.T) {
	r, _ := appRig(t)
	p := Pick{ID: "open_headunit"}
	r.prep("ok", p)
	if j := r.run(p); j.Result != "ok" || r.car.Names[ohPkg] != "4.0.0" {
		t.Fatal(j, r.car.Names)
	}
	p.Ver = "latest"
	r.prep("ok", p)
	_, v := r.call("plan", map[string]any{"picks": []Pick{p}})
	if n := v["rows"].([]any)[0].(map[string]any)["note"].(string); !strings.Contains(n, "لم يجرّبه أحد") {
		t.Fatal(n)
	}
	if j := r.run(p); j.Result != "ok" || r.car.Names[ohPkg] != "5.0" {
		t.Fatal(j, r.car.Names)
	}
	// الرجوع للأقدم مرفوض
	p.Ver = ""
	if j := r.prep("failed", p); !strings.Contains(strings.Join(j.Lines, ""), "أحدث") {
		t.Fatal(j)
	}
}

func TestDownloadRefuses(t *testing.T) {
	bad := func(name, want string, ch func(n *net1, a *SourceApp)) {
		t.Run(name, func(t *testing.T) {
			r, n := appRig(t)
			a := appByID("aerial")
			ch(n, a)
			j := r.prep("failed", Pick{ID: "app_aerial"})
			if !strings.Contains(strings.Join(j.Lines, "\n"), want) {
				t.Fatal(j.Lines)
			}
			m, _ := filepath.Glob(filepath.Join(dataDir, "apk", "*"))
			if len(m) != 0 {
				t.Fatal("بقي ملف ", m)
			}
		})
	}
	f := "/theothernt/AerialViews/releases/download/v5.0/aerial-views-5.0.apk"
	pkg := "com.neilturner.aerialviews"
	bad("tampered", "بصمة", func(n *net1, a *SourceApp) { n.files[f] = mkAPK(pkg, "5.0", 9, certA) })
	bad("signer", "توقيع", func(n *net1, a *SourceApp) {
		n.release(a.Src.Repo, "v5.0", "aerial-views-5.0.apk", mkAPK(pkg, "5.0", 9, "غريب"))
	})
	bad("package", "اسم حزمة", func(n *net1, a *SourceApp) {
		n.release(a.Src.Repo, "v5.0", "aerial-views-5.0.apk", mkAPK("evil.app", "5.0", 9, certA))
	})
	bad("not-apk", "ليس تطبيقًا", func(n *net1, a *SourceApp) { n.release(a.Src.Repo, "v5.0", "aerial-views-5.0.apk", []byte("<html>")) })
	bad("missing", "404", func(n *net1, a *SourceApp) { delete(n.files, f) })
	bad("no-asset", "بدون ملف", func(n *net1, a *SourceApp) { n.release(a.Src.Repo, "v5.0", "other.txt", nil) })
	bad("offline", "الإنترنت", func(n *net1, a *SourceApp) { n.srv.Close() })
	t.Run("first-signer-remembered", func(t *testing.T) { // تطبيق لا نعرف توقيعه مسبقًا
		r, n := appRig(t)
		p := Pick{ID: "app_mhome"}
		r.prep("ok", p)
		n.ya["/MHome"] = nil
		n.yandex("/MHome", "MHome_6.0.apk", mkAPK("test.pkg.mhome", "6.0", 999, "غريب"))
		r.s.lib.Latest = map[string]Rel{}
		if j := r.prep("failed", p); !strings.Contains(strings.Join(j.Lines, "\n"), "توقيع الملف يختلف") {
			t.Fatal(j.Lines)
		}
		// والتوقيع محفوظ بعد إعادة التشغيل
		if openLibrary(dataDir).Signers["mhome"] != sum([]byte(certA)) {
			t.Fatal("لم يُحفظ")
		}
	})
	t.Run("https-only", func(t *testing.T) {
		if _, err := get("http://example.com/x", false); err == nil {
			t.Fatal("قبل عنوانًا غير مشفّر")
		}
	})
	t.Run("rate-limit", func(t *testing.T) { // يعرف الإصدار من التحويل
		r, n := appRig(t)
		n.limit = true
		r.prep("ok", Pick{ID: "app_aerial"})
	})
	t.Run("offline-at-the-car", func(t *testing.T) { // نزّل في البيت، وركّب بدون إنترنت
		r, n := appRig(t)
		p := []Pick{{ID: "app_aerial"}, {ID: "app_telegram"}, {ID: "app_gauto"}}
		r.prep("ok", p...)
		n.srv.Close()
		r.s.lib.Latest = map[string]Rel{}
		r.prep("ok", p...)
		if j := r.run(p...); j.Result != "ok" {
			t.Fatal(j)
		}
	})
	t.Run("corrupted-on-disk", func(t *testing.T) {
		r, _ := appRig(t)
		p := Pick{ID: "app_aerial"}
		r.prep("ok", p)
		os.WriteFile(filepath.Join(dataDir, "apk", r.s.lib.Files["aerial@latest"].File), []byte("x"), 0o644)
		if code, _ := r.call("plan", map[string]any{"picks": []Pick{p}}); code != 400 {
			t.Fatal("استخدم ملفًا تغيّر على القرص")
		}
		r.prep("ok", p)
	})
}

func TestSamePackageConflict(t *testing.T) {
	r, _ := appRig(t)
	if j := r.prep("failed", Pick{ID: "open_headunit"}, Pick{ID: "app_gauto"}); !strings.Contains(strings.Join(j.Lines, "\n"), "لا يجتمعان") {
		t.Fatal(j.Lines)
	}
	old := filepath.Join(dataDir, "old.apk")
	os.WriteFile(old, mkAPK(ohPkg, "1.0", 1, "توقيع ثاني"), 0o644)
	r.car.Pkgs[ohPkg], r.car.Files[ohPkg], r.car.Ver[ohPkg] = "/data/app/"+ohPkg+"-1/base.apk", old, 1
	r.car.Alien[ohPkg] = true
	p := Pick{ID: "open_headunit"}
	r.prep("ok", p)
	if len(r.s.conflicts) != 1 {
		t.Fatal(r.s.conflicts)
	}
	if j := r.run(p); j.Result != "failed" || r.car.Names[ohPkg] == "4.0.0" {
		t.Fatal("بدّل بدون سؤال", j)
	}
	p.Replace = true
	r.prep("ok", p)
	if len(r.s.conflicts) != 0 {
		t.Fatal(r.s.conflicts)
	}
	if j := r.run(p); j.Result != "ok" {
		t.Fatal(j)
	}
}

func TestUpdates(t *testing.T) {
	r, n := appRig(t)
	n.release(selfRepo, "v9.9", "MonjaroTool.zip", []byte("x"))
	put := func(id string, name string, code int) {
		a := appByID(id)
		r.car.Pkgs[a.Pkg], r.car.Names[a.Pkg], r.car.Ver[a.Pkg] = "/data/app/"+a.Pkg+"-1/base.apk", name, code
	}
	put("mconfig", "4.9", 3)
	put("aerial", "5.0", 9)
	put("mhud", "7.0", 9)
	put("telegram", "1", 1)
	put("openheadunit", "4.0.0", 100)
	f := filepath.Join(dataDir, "oh.apk")
	os.WriteFile(f, mkAPK(ohPkg, "4.0.0", 100, certA), 0o644)
	r.car.Files[ohPkg] = f
	appByID("diauto").Signer = "x"
	r.car.Log = nil
	if code, v := r.call("checkupdates", map[string]any{}); code != 200 {
		t.Fatal(v)
	}
	if j := r.wait(); j.Result != "ok" {
		t.Fatal(j)
	}
	for _, l := range r.car.Log {
		if isWrite(l) {
			t.Fatal("المتابعة كتبت ", l)
		}
	}
	got := map[string]UpdateRow{}
	for _, x := range r.s.updates {
		if x.ID != "" {
			got[x.ID] = x
		}
	}
	for id, w := range map[string]string{"app_mconfig": "update", "app_aerial": "same", "app_mhud": "newer", "app_telegram": "self", "open_headunit": "update", "app_gnss": "missing", "app_mhome": "unknown", "app_autokit": "missing"} {
		if got[id].State != w {
			t.Error(id, got[id])
		}
	}
	if !got["open_headunit"].Untried || got["app_gauto"].ID != "" || got["app_diauto"].ID != "" {
		t.Fatal(got["open_headunit"], got["app_gauto"], got["app_diauto"])
	}
	no := 0
	for _, x := range r.s.updates {
		if x.State == "nosource" && x.ID == "" {
			no++
		}
	}
	if no == 0 {
		t.Fatal("لم يذكر ما لا يقدر يتابعه")
	}
	// التحديث بضغطة، ثم يختفي من القائمة
	p := []Pick{{ID: "app_mconfig", Ver: "latest"}, {ID: "open_headunit", Ver: "latest"}}
	r.prep("ok", p...)
	if j := r.run(p...); j.Result != "ok" {
		t.Fatal(j)
	}
	r.call("checkupdates", map[string]any{})
	r.wait()
	for _, x := range r.s.updates {
		if x.State == "update" {
			t.Fatal(x)
		}
	}
	_, v := r.call("self", nil)
	if v["update"] != true || v["latest"] != "9.9" {
		t.Fatal(v)
	}
	delete(n.gh, selfRepo)
	r.s.checkSelf(true)
	if _, v := r.call("self", nil); v["update"] != false {
		t.Fatal(v)
	}
}

func TestGooglePlatformTools(t *testing.T) {
	r, n := appRig(t)
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, x := range []string{"adb.exe", "AdbWinApi.dll", "AdbWinUsbApi.dll", "NOTICE.txt"} {
		w, _ := z.Create("platform-tools/" + x)
		w.Write([]byte("x"))
	}
	z.Close()
	n.files["/pt.zip"] = b.Bytes()
	if code, _ := r.call("adbget", map[string]any{}); code != 400 || slices.Contains(n.hits, "/pt.zip") {
		t.Fatal("نزّل بدون موافقة على الشروط")
	}
	r.call("adbget", map[string]any{"Agree": true})
	if j := r.wait(); j.Result != "ok" || !fileExists(filepath.Join(dataDir, "platform-tools", "adb.exe")) {
		t.Fatal(j)
	}
}

func TestMarket(t *testing.T) {
	r, _ := appRig(t)
	if code, v := r.call("market", map[string]any{"Pkg": "com.plexapp.android"}); code != 400 || !strings.Contains(v["error"].(string), "Aurora") {
		t.Fatal(v)
	}
	r.car.Pkgs["com.aurora.store"] = "/data/app/a-1/base.apk"
	r.call("market", map[string]any{"Pkg": "com.plexapp.android"})
	if l := r.car.Log[len(r.car.Log)-1]; !strings.Contains(l, "market://details?id=com.plexapp.android -p com.aurora.store") {
		t.Fatal(l)
	}
	if code, _ := r.call("market", map[string]any{"Pkg": "x.y; reboot"}); code != 400 {
		t.Fatal("قبل اسمًا غريبًا")
	}
}

func TestVersions(t *testing.T) {
	for _, x := range [][3]string{{"49.2", "49", ">"}, {"0.10", "0.9", ">"}, {"v.4.2.2-geely", "4.2.2", "="}, {"DiPlay_0.2.22_G3.2.apk", "0.2.22", "="}, {"v2.13.0", "2.13", "="}, {"v49.1", "v49.2", "<"}} {
		c := cmpVer(x[0], x[1])
		if (c > 0) != (x[2] == ">") || (c < 0) != (x[2] == "<") {
			t.Fatal(x, c)
		}
	}
}

// القائمة نفسها: كل طريقة لها ما ينفذها فعلًا
func TestCatalogPromises(t *testing.T) {
	n := map[string]int{}
	by := map[string]bool{}
	for _, a := range apps {
		by[a.Entry] = true
		if a.Maker == "" || a.Page == "" || a.License == "" {
			t.Fatal("بيانات ناقصة ", a.ID)
		}
		if a.Signer == "" && a.Src.Type == "github" {
			t.Fatal("مصدر GitHub بدون توقيع معروف ", a.ID)
		}
	}
	builtin := []string{"تثبيت التطبيقات من الكمبيوتر", "تفعيل الواي فاي", "إظهار خيارات المطور", "تسريع خرائط جوجل", "إرجاع شريط الحالة"}
	for _, e := range manual {
		n[e.How]++
		switch e.How {
		case "auto":
			if !by[e.Name] && !slices.Contains(builtin, e.Name) {
				t.Error("وعد بدون تنفيذ: ", e.Name)
			}
		case "store":
			if len(e.Play) == 0 {
				t.Error("بدون صفحة متجر: ", e.Name)
			}
		case "file":
			if e.Why == "" {
				t.Error("بدون سبب: ", e.Name)
			}
		}
		if strings.Contains(e.Method, "من القروب") {
			t.Error("ما زال يرسله للقروب: ", e.Name)
		}
		if e.App != "" && appByID(e.App) == nil {
			t.Error(e.App)
		}
	}
	if len(manual) != 59 {
		t.Fatal(len(manual))
	}
	fmt.Println(n)
}

// اختبار اختياري على المصادر الحقيقية: LIVE=1
func TestLive(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip()
	}
	for _, a := range apps {
		if a.Src.Type != "github" || a.Src.Asset == "" {
			continue
		}
		r := newRig(t)
		t0 := time.Now()
		i, err := r.s.fetch(a, "latest")
		if err != nil {
			t.Error(a.ID, err)
			continue
		}
		fmt.Println(a.ID, i.Package, i.VersionName, i.Size, time.Since(t0).Round(time.Millisecond))
		if a.Tried != nil {
			if i, err = r.s.fetch(a, "tried"); err != nil || i.VersionName != a.Tried.Ver {
				t.Error(a.ID, err, i)
			}
		}
	}
}
