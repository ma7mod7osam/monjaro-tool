package main

// مصادر التطبيقات: من أين ينزّل كل تطبيق، وكيف نعرف آخر إصدار، وكيف نتأكد أن الملف من صاحبه.
// لا يوجد هنا أي ملف تطبيق. كل تنزيل يتم من مصدر المطور مباشرة إلى جهاز المستخدم.

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed apps.json
var appsJSON []byte

type Source struct {
	Type  string `json:"type"` // github, yandex, fdroid, url
	Repo  string `json:"repo,omitempty"`
	Path  string `json:"path,omitempty"`
	URL   string `json:"url,omitempty"`
	Match string `json:"match,omitempty"`
	Asset string `json:"asset,omitempty"` // اسم الملف مع {v} إذا كان ثابتًا، يُستخدم إذا تعذّرت واجهة GitHub
	re    *regexp.Regexp
}

type Tried struct {
	Ver string `json:"ver"`
	URL string `json:"url"`
	SHA string `json:"sha"`
}

type Phone struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	QR      string `json:"qr"`
	Android bool   `json:"android"`
}

type SourceApp struct {
	ID         string   `json:"id"`
	Feature    string   `json:"feature"`
	Entry      string   `json:"entry"` // اسمه في قائمة المميزات
	Name       string   `json:"name"`
	Pkg        string   `json:"pkg"` // معروف من مصدر موثوق، أو فارغ حتى أول تنزيل
	Maker      string   `json:"maker"`
	Page       string   `json:"page"`
	License    string   `json:"license"`
	Src        Source   `json:"src"`
	Signer     string   `json:"signer"` // بصمة شهادة المطور التي تأكدت منها
	Tried      *Tried   `json:"tried"`  // إصدار محدد جرّبه أعضاء، متاح للتنزيل
	TriedVer   string   `json:"triedVer"`
	Setup      bool     `json:"setup"`      // أعطه الأذونات التي يطلبها
	Install    bool     `json:"install"`    // اسمح له بتثبيت التطبيقات
	Background bool     `json:"background"` // يعمل في الخلفية
	Mock       bool     `json:"mock"`       // يحدد موقع السيارة
	Boot       bool     `json:"boot"`
	Insecure   bool     `json:"insecure"` // عنوان الشركة بدون تشفير
	SelfUpdate bool     `json:"selfUpdate"`
	Part       bool     `json:"part"` // جزء من تطبيق آخر، لا يظهر وحده
	With       []string `json:"with"`
	After      []string `json:"after"`
	Figs       []string `json:"figs"`
	Note       string   `json:"note"`
	Phone      *Phone   `json:"phone"`
	Status     string   `json:"status"` // إذا اختلفت تجربة التطبيق نفسه عن الميزة
	Proof      string   `json:"proof"`
}

var apps []*SourceApp

func appByID(id string) *SourceApp {
	for _, a := range apps {
		if a.ID == id {
			return a
		}
	}
	return nil
}

func (a *SourceApp) featureID() string {
	if a.Feature != "" {
		return a.Feature
	}
	return "app_" + a.ID
}

func (a *SourceApp) sourceName() string {
	switch a.Src.Type {
	case "github":
		return "GitHub"
	case "yandex":
		return "صفحة المطورين MonjaroDev"
	case "fdroid":
		return "F-Droid"
	}
	return "موقع " + a.Maker
}

// initApps يقرأ القائمة ويضيف ميزة تنفيذ لكل تطبيق.
func initApps() {
	if err := json.Unmarshal(appsJSON, &apps); err != nil {
		panic(err)
	}
	var fs []Feature
	for _, a := range apps {
		if a.Src.Match != "" {
			a.Src.re = regexp.MustCompile(a.Src.Match)
		}
		if a.Pkg != "" && knownApps[a.Pkg] == "" {
			knownApps[a.Pkg] = a.Name
		}
		e := entry(a.Entry)
		if e == nil {
			panic("لا يوجد في القائمة: " + a.Entry)
		}
		if a.Feature != "" { // مكتوبة بالتفصيل في features.go
			for i := range features {
				if features[i].ID == a.Feature {
					features[i].app = a
				}
			}
			continue
		}
		f := Feature{
			ID: a.featureID(), Group: e.Section, Name: a.Name, What: e.What, Status: e.Status, Proof: e.Proof,
			Risk: "low", Risks: e.Risks, Undo: "يحذف التطبيق، أو يرجع نسختك السابقة إذا كان مثبتًا من قبل.",
			After: a.After, Hidden: a.Part, app: a,
		}
		if a.Status != "" {
			f.Status, f.Proof = a.Status, a.Proof
		}
		if a.Note != "" {
			f.Risks += " " + a.Note
		}
		if a.Insecure {
			f.Risk = "mid"
		}
		fs = append(fs, f)
	}
	features = append(fs, features...)
	// الواي فاي أولًا لأن أغلب التطبيقات تحتاجه
	slices.SortStableFunc(features, func(x, y Feature) int { return rank(x) - rank(y) })
}

func rank(f Feature) int {
	switch {
	case f.ID == "wifi":
		return 0
	case f.app != nil:
		return 1
	}
	return 2
}

// appOps خطوات تثبيت التطبيق وضبطه. الأذونات تؤخذ مما يطلبه التطبيق نفسه في ملفه، ولا نزيد عليها.
func (a *SourceApp) appOps(k *APKInfo) []Op {
	d := "تثبيت " + a.Name + " " + k.VersionName
	if a.Setup {
		d += " مع أذوناته"
	}
	o := []Op{{Kind: "install", Pkg: k.Package, APK: k.Path, All: a.Setup, Desc: d}}
	if a.Background {
		o = append(o, Op{Kind: "whitelist", Pkg: k.Package, Desc: "السماح له بالعمل في الخلفية"})
	}
	if a.Setup && k.wants("android.permission.SYSTEM_ALERT_WINDOW") {
		o = append(o, Op{Kind: "appop", Pkg: k.Package, Key: "SYSTEM_ALERT_WINDOW", Val: "allow", Desc: "السماح له بالظهور فوق التطبيقات"})
	}
	if a.Install && k.wants("android.permission.REQUEST_INSTALL_PACKAGES") {
		o = append(o, Op{Kind: "appop", Pkg: k.Package, Key: "REQUEST_INSTALL_PACKAGES", Val: "allow", Desc: "السماح له بتثبيت التطبيقات التي تختارها"})
	}
	if a.Mock {
		o = append(o, Op{Kind: "appop", Pkg: k.Package, Key: mockOp, Val: "allow", Desc: "السماح له بتحديد موقع السيارة"})
	}
	if a.Boot {
		o = append(o, Op{Kind: "access", Pkg: k.Package, Val: accBoot, Desc: "تشغيل خدمة GPS مع بداية الشاشة"}, accOn())
	}
	return o
}

// ---------- المكتبة: ما نزّلناه وما عرفناه عن آخر الإصدارات ----------

type Rel struct {
	Ver     string `json:"ver"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	SHA     string `json:"sha"`
	Date    string `json:"date"`
	Checked int64  `json:"checked"`
	Err     string `json:"err,omitempty"`
}

type Got struct {
	Ver    string `json:"ver"`
	File   string `json:"file"`
	SHA    string `json:"sha"`
	Pkg    string `json:"pkg"`
	Code   uint32 `json:"code"`
	Signer string `json:"signer"`
}

type Library struct {
	mu      sync.Mutex
	path    string
	Latest  map[string]Rel    `json:"latest"`
	Files   map[string]Got    `json:"files"`   // المعرّف@tried أو المعرّف@latest
	Signers map[string]string `json:"signers"` // أول توقيع رأيناه لكل تطبيق
	Self    Rel               `json:"self"`
}

func openLibrary(dir string) *Library {
	l := &Library{path: filepath.Join(dir, "library.json")}
	if b, err := os.ReadFile(l.path); err == nil {
		json.Unmarshal(b, l)
	}
	if l.Latest == nil {
		l.Latest = map[string]Rel{}
	}
	if l.Files == nil {
		l.Files = map[string]Got{}
	}
	if l.Signers == nil {
		l.Signers = map[string]string{}
	}
	return l
}

func (l *Library) save() {
	b, _ := json.MarshalIndent(l, "", " ")
	if os.WriteFile(l.path+".tmp", b, 0o644) == nil {
		os.Rename(l.path+".tmp", l.path)
	}
}

// pkg اسم الحزمة المعروف للتطبيق، من القائمة أو من أول تنزيل.
func (l *Library) pkg(a *SourceApp) string {
	for _, w := range []string{"latest", "tried"} {
		if g, ok := l.Files[a.ID+"@"+w]; ok && g.Pkg != "" {
			return g.Pkg
		}
	}
	return a.Pkg
}

// ---------- الشبكة ----------

var (
	apiGitHub = "https://api.github.com"
	webGitHub = "https://github.com"
	apiYandex = "https://cloud-api.yandex.net/v1/disk/public/resources"
	apiFDroid = "https://f-droid.org"
	adbURL    = "https://dl.google.com/android/repository/platform-tools-latest-windows.zip"
	allowHTTP = false // للاختبارات فقط
)

const (
	yandexKey = "https://disk.yandex.ru/d/QzxZ6YIC1uUzxg" // «Зеркало ПО» في صفحة MonjaroDev
	selfRepo  = "ma7mod7osam/monjaro-tool"
)

func client(insecure bool) *http.Client {
	return &http.Client{Timeout: 30 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 6 {
			return errors.New("تحويلات كثيرة")
		}
		if r.URL.Scheme != "https" && !insecure && !allowHTTP {
			return errors.New("تحويل إلى عنوان غير مشفّر")
		}
		return nil
	}}
}

func get(u string, insecure bool) (*http.Response, error) {
	r, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}
	if r.URL.Scheme != "https" && !insecure && !allowHTTP {
		return nil, errors.New("عنوان غير مشفّر")
	}
	r.Header.Set("User-Agent", "MonjaroTool/"+version)
	x, err := client(insecure).Do(r)
	if err != nil {
		return nil, errors.New("تعذّر الوصول إلى " + r.URL.Hostname() + ". تأكد من الإنترنت على الكمبيوتر")
	}
	if x.StatusCode != 200 {
		x.Body.Close()
		return x, fmt.Errorf("%s رد برمز %d", r.URL.Hostname(), x.StatusCode)
	}
	return x, nil
}

func getJSON(u string, v any) (int, error) {
	r, err := get(u, false)
	if err != nil {
		if r != nil {
			return r.StatusCode, err
		}
		return 0, err
	}
	defer r.Body.Close()
	return 200, json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(v)
}

var verRe = regexp.MustCompile(`\d+(?:\.\d+)+`)

func verOf(s string) string {
	if v := verRe.FindString(s); v != "" {
		return v
	}
	return strings.Trim(s, "vV. ")
}

// cmpVer يقارن أرقام الإصدارات: 49.2 أحدث من 49، و0.10 أحدث من 0.9.
func cmpVer(a, b string) int {
	n := func(s string) []int {
		var o []int
		for _, x := range strings.Split(verOf(s), ".") {
			i, _ := strconv.Atoi(x)
			o = append(o, i)
		}
		return o
	}
	x, y := n(a), n(b)
	for i := 0; i < max(len(x), len(y)); i++ {
		p, q := 0, 0
		if i < len(x) {
			p = x[i]
		}
		if i < len(y) {
			q = y[i]
		}
		if p != q {
			return p - q
		}
	}
	return 0
}

type ghRelease struct {
	Tag    string `json:"tag_name"`
	Page   string `json:"html_url"`
	Date   string `json:"published_at"`
	Assets []struct {
		Name   string `json:"name"`
		Digest string `json:"digest"`
		URL    string `json:"browser_download_url"`
	} `json:"assets"`
}

func ghLatest(repo string) (ghRelease, int, error) {
	var g ghRelease
	c, err := getJSON(apiGitHub+"/repos/"+repo+"/releases/latest", &g)
	return g, c, err
}

// ghTag يعرف آخر إصدار من التحويل فقط، إذا رفضت واجهة GitHub بسبب كثرة الطلبات.
func ghTag(repo string) string {
	c := client(false)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	r, err := c.Get(webGitHub + "/" + repo + "/releases/latest/download/x")
	if err != nil {
		return ""
	}
	r.Body.Close()
	_, t, ok := strings.Cut(r.Header.Get("Location"), "/releases/download/")
	if !ok {
		return ""
	}
	t, _ = url.PathUnescape(strings.TrimSuffix(t, "/x"))
	return t
}

type yaItem struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Modified string `json:"modified"`
	SHA      string `json:"sha256"`
}

func yaList(p string) ([]yaItem, error) {
	var v struct {
		E struct {
			Items []yaItem `json:"items"`
		} `json:"_embedded"`
	}
	q := url.Values{"public_key": {yandexKey}, "path": {p}, "limit": {"200"}, "fields": {"_embedded.items.name,_embedded.items.type,_embedded.items.modified,_embedded.items.sha256"}}
	_, err := getJSON(apiYandex+"?"+q.Encode(), &v)
	return v.E.Items, err
}

var verDir = regexp.MustCompile(`^[vV]?\.?\d+(\.\d+)*$`)

func (s *Source) yandexLatest() (Rel, error) {
	pick := func(dir string, l []yaItem) (Rel, bool) {
		var best Rel
		for _, x := range l {
			if x.Type != "dir" && s.re.MatchString(x.Name) {
				if v := verOf(x.Name); best.URL == "" || cmpVer(v, best.Ver) > 0 {
					best = Rel{Ver: v, Name: x.Name, URL: dir + "/" + x.Name, SHA: x.SHA, Date: day(x.Modified)}
				}
			}
		}
		return best, best.URL != ""
	}
	l, err := yaList(s.Path)
	if err != nil {
		return Rel{}, err
	}
	if r, ok := pick(s.Path, l); ok {
		return r, nil
	}
	var dirs []yaItem
	for _, x := range l {
		if x.Type == "dir" && verDir.MatchString(x.Name) {
			dirs = append(dirs, x)
		}
	}
	slices.SortFunc(dirs, func(a, b yaItem) int { return cmpVer(b.Name, a.Name) })
	for i, d := range dirs {
		if i == 4 { // مجلد فاضي يحصل، نكمل للذي قبله
			break
		}
		l, err := yaList(s.Path + "/" + d.Name)
		if err != nil {
			return Rel{}, err
		}
		if r, ok := pick(s.Path+"/"+d.Name, l); ok {
			if !verRe.MatchString(r.Name) {
				r.Ver = verOf(d.Name)
			}
			return r, nil
		}
	}
	return Rel{}, errors.New("لم أجد ملف التطبيق في صفحة المطورين")
}

func day(s string) string {
	if len(s) >= 10 {
		return s[:10]
	}
	return s
}

// find يسأل المصدر عن آخر إصدار. لا ينزّل شيئًا.
func (a *SourceApp) find() (Rel, error) {
	s := &a.Src
	switch s.Type {
	case "github":
		g, code, err := ghLatest(s.Repo)
		if err != nil {
			if t := ghTag(s.Repo); (code == 403 || code == 429 || code == 0) && t != "" && s.Asset != "" {
				v := verOf(t)
				n := strings.ReplaceAll(s.Asset, "{v}", v)
				return Rel{Ver: v, Name: n, URL: webGitHub + "/" + s.Repo + "/releases/download/" + url.PathEscape(t) + "/" + n}, nil
			}
			return Rel{}, err
		}
		for _, x := range g.Assets {
			if s.re.MatchString(x.Name) {
				return Rel{Ver: verOf(g.Tag), Name: x.Name, URL: x.URL, SHA: strings.TrimPrefix(x.Digest, "sha256:"), Date: day(g.Date)}, nil
			}
		}
		return Rel{}, errors.New("آخر إصدار في صفحة المطور بدون ملف مناسب للشاشة")
	case "yandex":
		return s.yandexLatest()
	case "fdroid":
		var v struct {
			Code int `json:"suggestedVersionCode"`
			P    []struct {
				N string `json:"versionName"`
				C int    `json:"versionCode"`
			} `json:"packages"`
		}
		if _, err := getJSON(apiFDroid+"/api/v1/packages/"+s.Path, &v); err != nil {
			return Rel{}, err
		}
		for _, x := range v.P {
			if x.C == v.Code {
				n := fmt.Sprintf("%s_%d.apk", s.Path, x.C)
				return Rel{Ver: x.N, Name: n, URL: apiFDroid + "/repo/" + n}, nil
			}
		}
		return Rel{}, errors.New("لم أجد إصدارًا مناسبًا في F-Droid")
	case "url":
		return Rel{Name: path.Base(s.URL), URL: s.URL}, nil
	}
	return Rel{}, errors.New("مصدر غير معروف")
}

// link العنوان الفعلي للتنزيل. روابط صفحة المطورين مؤقتة وتُطلب وقت التنزيل.
func (a *SourceApp) link(r Rel) (string, error) {
	if a.Src.Type != "yandex" || strings.HasPrefix(r.URL, "http") {
		return r.URL, nil
	}
	var v struct {
		Href string `json:"href"`
	}
	q := url.Values{"public_key": {yandexKey}, "path": {r.URL}}
	if _, err := getJSON(apiYandex+"/download?"+q.Encode(), &v); err != nil {
		return "", err
	}
	u, err := url.Parse(v.Href)
	if err != nil || (!allowHTTP && (u.Scheme != "https" || !strings.HasSuffix(u.Hostname(), ".yandex.ru") && !strings.HasSuffix(u.Hostname(), ".yandex.net"))) {
		return "", errors.New("رابط التنزيل غير متوقع")
	}
	return v.Href, nil
}

// download ينزّل إلى ملف مؤقت ويحدّث شريط التقدم.
func download(u, dst string, insecure bool, max int64, prog func(done, total int64)) error {
	r, err := get(u, insecure)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	buf, n := make([]byte, 256<<10), int64(0)
	for {
		k, e := r.Body.Read(buf)
		if k > 0 {
			if _, err := f.Write(buf[:k]); err != nil {
				return errors.New("تعذّرت الكتابة على القرص")
			}
			n += int64(k)
			prog(n, r.ContentLength)
			if n > max {
				return errors.New("الملف أكبر من المتوقع")
			}
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return errors.New("انقطع التنزيل. أعد المحاولة")
		}
	}
	if r.ContentLength > 0 && n != r.ContentLength {
		return errors.New("انقطع التنزيل. أعد المحاولة")
	}
	return nil
}

// ---------- الربط مع البرنامج ----------

func (s *Server) latest(a *SourceApp, force bool) (Rel, error) {
	s.lib.mu.Lock()
	r, ok := s.lib.Latest[a.ID]
	s.lib.mu.Unlock()
	if ok && r.Err == "" && !force && time.Since(time.Unix(r.Checked, 0)) < 6*time.Hour {
		return r, nil
	}
	n, err := a.find()
	n.Checked = time.Now().Unix()
	if err != nil {
		n = r
		n.Err, n.Checked = err.Error(), time.Now().Unix()
	}
	s.lib.mu.Lock()
	s.lib.Latest[a.ID] = n
	s.lib.save()
	s.lib.mu.Unlock()
	return n, err
}

// which يحدد الإصدار: المجرّب إذا وُجد، إلا إذا طلب المستخدم الأحدث.
func (a *SourceApp) which(v string) string {
	if a.Tried != nil && v != "latest" {
		return "tried"
	}
	return "latest"
}

// have يرجع ملفًا نزّلناه سابقًا بعد التأكد أنه لم يتغير على القرص.
func (s *Server) have(a *SourceApp, w string) *APKInfo {
	s.lib.mu.Lock()
	g, ok := s.lib.Files[a.ID+"@"+w]
	s.lib.mu.Unlock()
	if !ok {
		return nil
	}
	p := filepath.Join(dataDir, "apk", g.File)
	if h, _, err := fileSHA256(p); err != nil || h != g.SHA {
		return nil
	}
	i, err := readAPK(p)
	if err != nil {
		return nil
	}
	i.File = g.File
	return i
}

// offline يستخدم ما نزل وفُحص من قبل إذا تعذّر الوصول إلى المصدر، مثل موقف السيارة بدون إنترنت.
func (s *Server) offline(a *SourceApp, w string, err error) (*APKInfo, error) {
	i := s.have(a, w)
	if i == nil || s.stopped() {
		return nil, err
	}
	s.logln("• " + a.Name + ": تعذّر الوصول إلى المصدر، فأستخدم " + i.VersionName + " المنزّل من قبل")
	return i, nil
}

// fetch ينزّل التطبيق من مصدره ويتأكد منه. يوقف ويحذف الملف عند أي اختلاف.
func (s *Server) fetch(a *SourceApp, w string) (*APKInfo, error) {
	var r Rel
	if w == "tried" {
		r = Rel{Ver: a.Tried.Ver, URL: a.Tried.URL, SHA: a.Tried.SHA, Name: path.Base(a.Tried.URL)}
	} else {
		var err error
		if r, err = s.latest(a, false); err != nil {
			return s.offline(a, w, err)
		}
	}
	if i := s.have(a, w); i != nil {
		s.lib.mu.Lock()
		same := s.lib.Files[a.ID+"@"+w].Ver == r.Ver && (r.SHA == "" || r.SHA == i.SHA256)
		s.lib.mu.Unlock()
		if same && r.Ver != "" {
			s.logln("• " + a.Name + " " + r.Ver + ": منزّل من قبل")
			return i, nil
		}
	}
	s.logln("▸ أنزّل " + strings.TrimSpace(a.Name+" "+r.Ver) + " من " + a.sourceName())
	u, err := a.link(r)
	if err != nil {
		return s.offline(a, w, err)
	}
	t := filepath.Join(dataDir, "apk", a.ID+"-"+w+".tmp")
	defer os.Remove(t)
	if err := download(u, t, a.Insecure, 400<<20, s.progress); err != nil {
		return s.offline(a, w, err)
	}
	i, err := readAPK(t)
	if err != nil {
		return nil, errors.New("الذي نزل ليس تطبيقًا سليمًا، فحذفته")
	}
	if r.SHA != "" && i.SHA256 != r.SHA {
		return nil, errors.New("بصمة الملف لا تطابق المنشور في المصدر، فحذفته")
	}
	sg := signer(t)
	if sg == "" {
		return nil, errors.New("لم أستطع قراءة توقيع التطبيق، فحذفته")
	}
	s.lib.mu.Lock()
	defer s.lib.mu.Unlock()
	known, first := a.Signer, false
	if known == "" {
		if known = s.lib.Signers[a.ID]; known == "" {
			known, first = sg, true
		}
	} else if i.Package != a.Pkg {
		return nil, errors.New("اسم حزمة الملف مختلف عن المتوقع، فحذفته")
	}
	if sg != known {
		return nil, errors.New("توقيع الملف يختلف عن توقيع المطور المعروف، فحذفته ووقفت")
	}
	name := i.Package + "-" + i.SHA256[:12] + ".apk"
	dst := filepath.Join(dataDir, "apk", name)
	os.Remove(dst)
	if err := os.Rename(t, dst); err != nil {
		return nil, err
	}
	i.Path, i.File = dst, name
	if r.Ver == "" {
		r.Ver = i.VersionName
	}
	s.lib.Files[a.ID+"@"+w] = Got{Ver: r.Ver, File: name, SHA: i.SHA256, Pkg: i.Package, Code: i.VersionCode, Signer: sg}
	if a.Signer == "" {
		s.lib.Signers[a.ID] = sg
	}
	s.lib.save()
	switch {
	case first:
		s.logln("✓ الملف سليم. سجّلت توقيع المطور، وأي تحديث بتوقيع ثاني سأوقفه")
	case r.SHA != "":
		s.logln("✓ البصمة والتوقيع مطابقان للمصدر")
	default:
		s.logln("✓ التوقيع مطابق للمطور")
	}
	return i, nil
}

func (s *Server) progress(done, total int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.job.Bytes, s.job.OfBytes = done, max(total, 0)
}

// expand يضيف الأجزاء التي لا يعمل التطبيق بدونها.
func expand(picks []Pick) []Pick {
	var out []Pick
	seen := map[string]bool{}
	add := func(p Pick) {
		k := p.ID + "|" + p.APK + "|" + p.Pkg
		if !seen[k] {
			seen[k] = true
			out = append(out, p)
		}
	}
	for _, p := range picks {
		if f := feature(p.ID); f != nil && f.app != nil {
			for _, w := range f.app.With {
				add(Pick{ID: appByID(w).featureID(), Ver: p.Ver, Replace: p.Replace})
			}
		}
		add(p)
	}
	return out
}

func feature(id string) *Feature {
	for i := range features {
		if features[i].ID == id {
			return &features[i]
		}
	}
	return nil
}

// triedNote تنبيه صريح إذا كان الإصدار أحدث مما جرّبه الأعضاء.
func (a *SourceApp) triedNote(w string, k *APKInfo) string {
	t := a.triedVer()
	switch {
	case t == "" || a.Src.Type == "url":
		return ""
	case cmpVer(k.VersionName, t) > 0:
		return "الإصدار " + k.VersionName + " أحدث من الإصدار الذي نعرف أن أعضاء جرّبوه (" + t + "). لم يجرّبه أحد في القروب بعد."
	}
	return ""
}

// appList ما تحتاجه الواجهة عن كل تطبيق.
func appList() []map[string]any {
	var o []map[string]any
	for _, a := range apps {
		if !a.Part {
			o = append(o, map[string]any{"id": a.featureID(), "entry": a.Entry, "name": a.Name, "maker": a.Maker, "page": a.Page, "license": a.License,
				"source": a.sourceName(), "tried": a.triedVer(), "choice": a.Tried != nil, "insecure": a.Insecure, "note": a.Note})
		}
	}
	return o
}

type Conflict struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Text string `json:"text"`
}

// prepare ينزّل كل ما تحتاجه الاختيارات ويقارنه بالمثبت. لا يغيّر شيئًا على السيارة.
func (s *Server) prepare(picks []Pick) (string, bool, []string) {
	d := detect(s.adb(), false)
	var bad []Conflict
	seen := map[string]string{}
	for _, p := range picks {
		f := feature(p.ID)
		if f == nil || f.app == nil {
			continue
		}
		if s.stopped() {
			return "stopped", false, nil
		}
		i, err := s.fetch(f.app, f.app.which(p.Ver))
		if err != nil {
			s.logln("✗ " + f.app.Name + ": " + err.Error())
			return "failed", false, nil
		}
		if o := seen[i.Package]; o != "" {
			s.logln("✗ " + f.app.Name + " و" + o + " لهما نفس اسم الحزمة، فلا يجتمعان. اختر واحدًا منهما")
			return "failed", false, nil
		}
		seen[i.Package] = f.app.Name
		if d.Status == "ok" {
			c := s.compare(d, i)
			switch {
			case c.State == "older":
				s.logln("✗ " + f.app.Name + ": المثبت على الشاشة أحدث (" + c.Version + ")، فلن أرجعه لإصدار أقدم")
				return "failed", false, nil
			case c.Signer == "differs" && !p.Replace:
				bad = append(bad, Conflict{p.ID, f.app.Name, "المثبت الآن (" + knownOr(i.Package) + ") موقّع من جهة ثانية. لازم ينحذف قبل التثبيت، وتنحذف إعداداته معه."})
			}
		}
		s.step()
	}
	s.mu.Lock()
	s.conflicts = bad
	s.mu.Unlock()
	return "ok", false, nil
}

func knownOr(p string) string {
	if n := knownApps[p]; n != "" {
		return n
	}
	return p
}

// ---------- متابعة الإصدارات ----------

type UpdateRow struct {
	ID        string `json:"id"` // معرّف الميزة
	Name      string `json:"name"`
	Pkg       string `json:"pkg"`
	Installed string `json:"installed"` // فارغ إذا غير مثبت
	Latest    string `json:"latest"`
	Date      string `json:"date"`
	State     string `json:"state"` // update, same, newer, missing, self, nosource, error, unknown
	Tried     string `json:"tried"` // آخر إصدار نعرف أن أعضاء جرّبوه
	Untried   bool   `json:"untried"`
	Source    string `json:"source"`
	Page      string `json:"page"`
	Text      string `json:"text"`
}

func (a *SourceApp) triedVer() string {
	if a.Tried != nil {
		return a.Tried.Ver
	}
	return a.TriedVer
}

func (s *Server) checkUpdates() (string, bool, []string) {
	d := detect(s.adb(), true)
	s.checkSelf(true)
	s.step()
	for _, a := range apps {
		if s.stopped() {
			return "stopped", false, nil
		}
		if a.Src.Type != "url" {
			if r, err := s.latest(a, true); err != nil {
				s.logln("✗ " + a.Name + ": " + err.Error())
			} else {
				s.logln("• " + a.Name + ": آخر إصدار " + r.Ver)
			}
		}
		s.step()
	}
	rows := s.updateRows(d)
	s.mu.Lock()
	s.updates = rows
	s.mu.Unlock()
	return "ok", false, nil
}

func (s *Server) updateRows(d *Device) []UpdateRow {
	r := &runner{a: s.adb(), d: d}
	on := map[string]string{}
	codes := map[string]uint64{}
	if d.Status == "ok" {
		for _, x := range d.Apps {
			v, c := r.installedVersion(x.Package)
			on[x.Package], codes[x.Package] = v, c
		}
	}
	s.lib.mu.Lock()
	defer s.lib.mu.Unlock()
	var out []UpdateRow
	covered := map[string]bool{}
	sharedOwner := func(a *SourceApp) bool { // GAuto وDiAuto وOpen Headunit لها نفس الاسم: نتابع صاحب التوقيع المثبت
		n := 0
		for _, b := range apps {
			if s.lib.pkg(b) == s.lib.pkg(a) {
				n++
			}
		}
		return n > 1
	}
	for _, a := range apps {
		p := s.lib.pkg(a)
		rel := s.lib.Latest[a.ID]
		row := UpdateRow{ID: a.featureID(), Name: a.Name, Pkg: p, Latest: rel.Ver, Date: rel.Date, Tried: a.triedVer(), Source: a.sourceName(), Page: a.Page}
		v, have := on[p]
		if d.Status == "ok" && p != "" && have {
			row.Installed = v
			if sharedOwner(a) {
				if o := s.owner(r, p); o != "" && o != a.ID {
					continue
				}
			}
			covered[p] = true
		}
		g, got := s.lib.Files[a.ID+"@latest"]
		row.Untried = row.Tried != "" && rel.Ver != "" && cmpVer(rel.Ver, row.Tried) > 0
		switch {
		case a.SelfUpdate && have:
			row.State, row.Text = "self", "يحدّث نفسه من داخله"
		case a.Src.Type == "url":
			row.State, row.Text = "nosource", "المصدر لا ينشر رقم الإصدار، فلا أقدر أتابع تحديثه"
			if !have {
				row.State = "missing"
			}
		case rel.Err != "":
			row.State, row.Text = "error", rel.Err
		case row.Installed == "" && !have:
			row.State = "missing"
			if p == "" {
				row.State, row.Text = "unknown", "أعرف هل هو مثبت بعد أول تنزيل"
			}
		case got && g.Ver == rel.Ver && codes[p] >= uint64(g.Code) && g.Code > 0, cmpVer(v, rel.Ver) == 0:
			row.State = "same"
		case cmpVer(v, rel.Ver) > 0:
			row.State, row.Text = "newer", "المثبت عندك أحدث من المنشور"
		default:
			row.State = "update"
		}
		out = append(out, row)
	}
	for _, x := range d.Apps {
		if !covered[x.Package] {
			out = append(out, UpdateRow{Name: knownOr(x.Package), Pkg: x.Package, Installed: on[x.Package], State: "nosource", Text: "لا أعرف له مصدرًا عامًا أتابعه"})
		}
	}
	return out
}

// owner يعرف من توقيع المثبت أي تطبيق هو، إذا اشترك أكثر من تطبيق في اسم الحزمة. النتيجة تُحفظ حتى لا يُسحب الملف كل مرة.
func (s *Server) owner(r *runner, pkg string) string {
	p := r.pkgPath(pkg)
	if p == "" {
		return ""
	}
	k := p + "|" + r.d.Serial
	sg, ok := s.owners[k]
	if !ok {
		t, err := os.MkdirTemp(dataDir, "own")
		if err != nil {
			return ""
		}
		defer os.RemoveAll(t)
		f := filepath.Join(t, "a.apk")
		if _, err := r.adb(5*time.Minute, "pull", p, f); err != nil {
			return ""
		}
		sg = signer(f)
		s.owners[k] = sg
	}
	if sg == "" {
		return ""
	}
	for _, a := range apps {
		if a.Signer == sg || s.lib.Signers[a.ID] == sg {
			return a.ID
		}
	}
	// توقيع لا نعرفه: في القروب هذا غالبًا GAuto قبل أول تنزيل له
	return "gauto"
}

func (r *runner) installedVersion(pkg string) (string, uint64) {
	out, _ := r.sh("dumpsys package " + pkg)
	name, code := "", uint64(0)
	for _, l := range strings.Fields(out) {
		if x, ok := strings.CutPrefix(l, "versionCode="); ok && code == 0 {
			fmt.Sscanf(x, "%d", &code)
		}
		if x, ok := strings.CutPrefix(l, "versionName="); ok && name == "" {
			name = x
		}
	}
	return name, code
}

// checkSelf هل نُشر إصدار أحدث من هذا البرنامج؟
func (s *Server) checkSelf(force bool) Rel {
	if fromStore() { // المتجر يحدّث نسخته، فلا نسأل GitHub
		return Rel{}
	}
	s.lib.mu.Lock()
	r := s.lib.Self
	s.lib.mu.Unlock()
	if !force && time.Since(time.Unix(r.Checked, 0)) < 20*time.Hour {
		return r
	}
	n := Rel{Checked: time.Now().Unix()}
	g, code, err := ghLatest(selfRepo)
	switch {
	case err == nil:
		n.Ver, n.URL, n.Date = verOf(g.Tag), g.Page, day(g.Date)
	case code == 404: // لا يوجد إصدار منشور بعد
	default:
		if t := ghTag(selfRepo); t != "" {
			n.Ver, n.URL = verOf(t), webGitHub+"/"+selfRepo+"/releases/latest"
		} else {
			n.Err = err.Error()
		}
	}
	s.lib.mu.Lock()
	s.lib.Self = n
	s.lib.save()
	s.lib.mu.Unlock()
	return n
}
