package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Op خطوة واحدة على السيارة. لكل خطوة: أمر معروف، قراءة للقيمة الأصلية، تنفيذ، تحقق، وتراجع.
type Op struct {
	Kind string `json:"kind"` // install, uninstall, prop, setting, unset, appop, grant, access, whitelist, compile
	Pkg  string `json:"pkg,omitempty"`
	Key  string `json:"key,omitempty"` // مفتاح الخاصية أو الإعداد أو الصلاحية
	NS   string `json:"ns,omitempty"`  // global / secure
	Val  string `json:"val,omitempty"`
	APK  string `json:"apk,omitempty"`
	All  bool   `json:"all,omitempty"` // install -g
	Desc string `json:"desc"`
}

// Change سجل ما كان قبل التنفيذ وما صار بعده. يُكتب على القرص قبل لمس السيارة.
type Change struct {
	Op        Op     `json:"op"`
	Feature   string `json:"feature"`
	Before    string `json:"before"`
	HadBefore bool   `json:"hadBefore"`
	Backup    string `json:"backup,omitempty"`
	State     string `json:"state"` // pending, applied, same, failed, undone
	Note      string `json:"note,omitempty"`
}

type Session struct {
	ID       string    `json:"id"`
	Time     string    `json:"time"`
	Serial   string    `json:"serial"`
	Firmware string    `json:"firmware"`
	Demo     bool      `json:"demo"`
	Changes  []*Change `json:"changes"`
	path     string
}

func q(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Commands تعرض الأوامر كما ستُرسل بالضبط (تستخدمها المعاينة).
func (o Op) Commands() []string {
	switch o.Kind {
	case "install":
		g := ""
		if o.All {
			g = "-g "
		}
		return []string{"adb install -r " + g + filepath.Base(o.APK)}
	case "uninstall":
		return []string{"adb uninstall " + o.Pkg}
	case "prop":
		return []string{"adb root", "adb shell setprop " + o.Key + " " + o.Val, "adb unroot"}
	case "setting":
		return []string{"adb shell settings put " + o.NS + " " + o.Key + " " + o.Val}
	case "unset":
		return []string{"adb shell settings delete " + o.NS + " " + o.Key}
	case "appop":
		return []string{"adb shell appops set " + o.Pkg + " " + o.Key + " " + o.Val}
	case "grant":
		return []string{"adb shell pm grant " + o.Pkg + " " + o.Key}
	case "access":
		return []string{"adb shell settings put secure enabled_accessibility_services <القائمة الحالية>:" + o.Val}
	case "whitelist":
		return []string{"adb shell dumpsys deviceidle whitelist +" + o.Pkg}
	case "compile":
		return []string{"adb shell cmd package compile -m speed -f " + o.Pkg}
	}
	return nil
}

type runner struct {
	a   ADB
	d   *Device
	log func(string)
	dir string
}

func (r *runner) sh(cmd string) (string, error) { return r.d.sh(r.a, cmd) }

func (r *runner) adb(t time.Duration, args ...string) (string, error) {
	return r.a.Exec(t, append([]string{"-s", r.d.Serial}, args...)...)
}

// same يتأكد قبل كل خطوة أن السيارة نفسها ما زالت متصلة وبنفس الإصدار.
func (r *runner) same() error {
	m, f := r.d.prop(r.a, "ro.product.model"), r.d.prop(r.a, "ro.build.display.id")
	if m == "" {
		return errors.New("انقطع الاتصال بالسيارة")
	}
	if m != r.d.Model || f != r.d.Firmware {
		return fmt.Errorf("تغيّر الجهاز المتصل (%s %s)، أوقفت التنفيذ", m, f)
	}
	return nil
}

func (r *runner) pkgPath(p string) string {
	s, _ := r.sh("pm path " + p)
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(l, "package:") {
			return strings.TrimPrefix(strings.TrimSpace(l), "package:")
		}
	}
	return ""
}

// settings get يرجع null إذا كان الإعداد غير موجود أصلًا
func (r *runner) getSetting(ns, k string) (string, bool, error) {
	s, err := r.sh("settings get " + ns + " " + k)
	if err != nil {
		return "", false, err
	}
	if s == "null" {
		return "", false, nil
	}
	return s, true, nil
}

func (r *runner) getAppop(pkg, op string) (string, error) {
	s, err := r.sh("appops get " + pkg + " " + op)
	if err != nil {
		return "", err
	}
	for _, l := range strings.Split(s, "\n") {
		if i := strings.LastIndex(l, ": "); i >= 0 {
			return strings.Fields(l[i+2:] + " ;")[0], nil
		}
	}
	return "default", nil
}

func cleanMode(m string) string { return strings.TrimSuffix(m, ";") }

func (r *runner) hasGrant(pkg, perm string) bool {
	s, _ := r.sh("dumpsys package " + pkg)
	return strings.Contains(s, perm+": granted=true")
}

func (r *runner) root() (bool, error) {
	if s, _ := r.sh("id -u"); s == "0" {
		return false, nil
	}
	out, _ := r.adb(20*time.Second, "root")
	if strings.Contains(out, "cannot run as root") {
		return false, errors.New("هذه النسخة من الشاشة لا تسمح بهذا التغيير من الكمبيوتر")
	}
	time.Sleep(rootDelay)
	if _, err := r.adb(30*time.Second, "wait-for-device"); err != nil {
		return true, errors.New("السيارة لم ترجع بعد طلب الصلاحية. افصل السلك وأعد توصيله")
	}
	if s, _ := r.sh("id -u"); s != "0" {
		return true, errors.New("لم تُمنح صلاحية التغيير من السيارة")
	}
	return true, nil
}

func (r *runner) unroot() {
	r.adb(20*time.Second, "unroot")
	time.Sleep(rootDelay)
	r.adb(30*time.Second, "wait-for-device")
}

var rootDelay = 2 * time.Second

func (r *runner) setprop(k, v string) error {
	el, err := r.root()
	if el {
		defer r.unroot()
	}
	if err != nil {
		return err
	}
	if v == "" {
		v = `""`
	}
	out, err := r.sh("setprop " + k + " " + v)
	if err != nil || strings.Contains(strings.ToLower(out), "fail") {
		return fmt.Errorf("رفضت السيارة التغيير: %s", firstLine(out, err))
	}
	if got := r.d.prop(r.a, k); got != strings.Trim(v, `"`) {
		return fmt.Errorf("القيمة لم تتغير (بقيت %q)", got)
	}
	return nil
}

func installErr(out string) string {
	m := map[string]string{
		"UPDATE_INCOMPATIBLE":        "نسخة موقّعة بتوقيع مختلف مثبتة قبل. افتح صفحة التحديث واختر «احذف القديم أولًا»",
		"VERSION_DOWNGRADE":          "المثبت على الشاشة أحدث من هذا الملف",
		"NO_MATCHING_ABIS":           "التطبيق لا يدعم معالج الشاشة",
		"OLDER_SDK":                  "التطبيق يحتاج أندرويد أحدث من نظام الشاشة",
		"INSUFFICIENT_STORAGE":       "ذاكرة الشاشة ممتلئة",
		"MISSING_SPLIT":              "هذا جزء من تطبيق مقسّم. تحتاج ملف APK كامل",
		"USER_RESTRICTED":            "الشاشة ترفض التثبيت. تأكد أن المفتاح الأول في قائمة المهندسين مطفي",
		"VERIFICATION_FAILURE":       "الشاشة ترفض التثبيت. تأكد أن المفتاح الأول في قائمة المهندسين مطفي",
		"INSTALL_FAILED_ABORTED":     "الشاشة رفضت التثبيت. تأكد أن المفتاح الأول في قائمة المهندسين مطفي",
		"PARSE_FAILED_NO_CERTIFICAT": "ملف التطبيق تالف أو غير موقّع",
	}
	for k, v := range m {
		if strings.Contains(out, k) {
			return v
		}
	}
	if strings.TrimSpace(out) == "" {
		return "فشل التثبيت بدون رسالة. إذا كان المفتاح الأول شغال فاطفه وأعد المحاولة"
	}
	return "فشل التثبيت: " + lastLine(out)
}

func lastLine(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return l[len(l)-1]
}

// before يقرأ القيمة الأصلية ويحفظ نسخة احتياطية. لا يغيّر شيئًا على السيارة.
func (r *runner) before(c *Change) error {
	o := c.Op
	if o.Pkg != "" && !validPkg(o.Pkg) {
		return errors.New("اسم تطبيق غير صالح")
	}
	switch o.Kind {
	case "install", "uninstall":
		p := r.pkgPath(o.Pkg)
		if p != "" && !strings.HasPrefix(p, "/data/app/") {
			return errors.New("هذا تطبيق من نظام السيارة، ولن أستبدله أو أحذفه")
		}
		if o.Kind == "uninstall" && p == "" {
			return errors.New("التطبيق غير مثبت")
		}
		if p != "" {
			c.HadBefore = true
			dst := filepath.Join(r.dir, o.Pkg+".apk")
			if _, err := os.Stat(dst); err == nil {
				dst = filepath.Join(r.dir, fmt.Sprintf("%s-%d.apk", o.Pkg, time.Now().UnixNano()))
			}
			if out, err := r.adb(5*time.Minute, "pull", p, dst); err != nil {
				return errors.New("تعذّر أخذ نسخة احتياطية من التطبيق الحالي: " + firstLine(out, err))
			}
			if st, err := os.Stat(dst); err != nil || st.Size() == 0 {
				return errors.New("النسخة الاحتياطية من التطبيق الحالي فارغة")
			}
			c.Backup = dst
		}
	case "prop":
		s, err := r.sh("getprop " + o.Key)
		if err != nil {
			return errors.New("تعذّرت قراءة القيمة الأصلية")
		}
		c.Before, c.HadBefore = s, s != ""
	case "setting", "unset":
		s, had, err := r.getSetting(o.NS, o.Key)
		if err != nil {
			return errors.New("تعذّرت قراءة القيمة الأصلية")
		}
		c.Before, c.HadBefore = s, had
	case "access":
		s, had, err := r.getSetting("secure", "enabled_accessibility_services")
		if err != nil {
			return errors.New("تعذّرت قراءة القيمة الأصلية")
		}
		c.Before, c.HadBefore = s, had
	case "appop":
		s, err := r.getAppop(o.Pkg, o.Key)
		if err != nil {
			return errors.New("تعذّرت قراءة الصلاحية الأصلية")
		}
		c.Before, c.HadBefore = cleanMode(s), true
	case "grant":
		c.HadBefore = r.hasGrant(o.Pkg, o.Key)
	case "whitelist":
		s, err := r.sh("dumpsys deviceidle whitelist")
		if err != nil {
			return errors.New("تعذّرت قراءة القائمة الأصلية")
		}
		c.HadBefore = strings.Contains(s, ","+o.Pkg+",")
	case "compile":
	default:
		return errors.New("خطوة غير معروفة")
	}
	if k := o.Kind; k == "compile" || k == "appop" || k == "grant" || k == "whitelist" || k == "access" {
		if r.pkgPath(o.Pkg) == "" {
			return errors.New("التطبيق غير مثبت على الشاشة: " + o.Pkg)
		}
	}
	return nil
}

func hasComp(list, comp string) bool {
	for _, x := range strings.Split(list, ":") {
		if x == comp {
			return true
		}
	}
	return false
}

// already: هل الوضع المطلوب موجود أصلًا؟
func (c *Change) already() bool {
	switch c.Op.Kind {
	case "prop", "setting":
		return c.HadBefore && c.Before == c.Op.Val
	case "unset":
		return !c.HadBefore
	case "appop":
		return c.Before == c.Op.Val
	case "grant", "whitelist":
		return c.HadBefore
	case "access":
		return hasComp(c.Before, c.Op.Val)
	}
	return false
}

func (r *runner) putAccess(list string) error {
	if list == "" {
		_, err := r.sh("settings delete secure enabled_accessibility_services")
		return err
	}
	if out, err := r.sh("settings put secure enabled_accessibility_services " + q(list)); err != nil {
		return errors.New(firstLine(out, err))
	}
	return nil
}

func (r *runner) apply(c *Change) error {
	o := c.Op
	fail := func(out string, err error) error {
		l := strings.ToLower(out)
		if err != nil || strings.Contains(l, "exception") || strings.Contains(l, "error:") || strings.Contains(l, "unknown") {
			return errors.New(firstLine(out, err))
		}
		return nil
	}
	switch o.Kind {
	case "install":
		args := []string{"install", "-r"}
		if o.All {
			args = append(args, "-g")
		}
		out, _ := r.adb(6*time.Minute, append(args, o.APK)...)
		if !strings.Contains(out, "Success") {
			return errors.New(installErr(out))
		}
		if r.pkgPath(o.Pkg) == "" {
			return errors.New("قالت السيارة إن التثبيت تم، لكن التطبيق لا يظهر فيها")
		}
	case "uninstall":
		out, _ := r.adb(2*time.Minute, "uninstall", o.Pkg)
		if !strings.Contains(out, "Success") {
			return errors.New("لم يُحذف: " + lastLine(out))
		}
	case "prop":
		return r.setprop(o.Key, o.Val)
	case "setting":
		out, err := r.sh("settings put " + o.NS + " " + o.Key + " " + q(o.Val))
		if e := fail(out, err); e != nil {
			return e
		}
		if v, _, _ := r.getSetting(o.NS, o.Key); v != o.Val {
			return fmt.Errorf("القيمة لم تتغير (بقيت %q)", v)
		}
	case "unset":
		out, err := r.sh("settings delete " + o.NS + " " + o.Key)
		if e := fail(out, err); e != nil {
			return e
		}
		if _, had, _ := r.getSetting(o.NS, o.Key); had {
			return errors.New("الإعداد لم يُحذف")
		}
	case "appop":
		out, err := r.sh("appops set " + o.Pkg + " " + o.Key + " " + o.Val)
		if e := fail(out, err); e != nil {
			return e
		}
		if v, _ := r.getAppop(o.Pkg, o.Key); cleanMode(v) != o.Val {
			return fmt.Errorf("الصلاحية لم تتغير (بقيت %q)", v)
		}
	case "grant":
		out, err := r.sh("pm grant " + o.Pkg + " " + o.Key)
		if e := fail(out, err); e != nil {
			return e
		}
		if !r.hasGrant(o.Pkg, o.Key) {
			return errors.New("السيارة لم تثبّت الصلاحية")
		}
	case "access":
		l := o.Val
		if c.Before != "" {
			l = c.Before + ":" + o.Val // نضيف للقائمة ولا نمسح الموجود
		}
		if err := r.putAccess(l); err != nil {
			return err
		}
		if v, _, _ := r.getSetting("secure", "enabled_accessibility_services"); !hasComp(v, o.Val) {
			return errors.New("السيارة لم تحفظ صلاحية الوصول")
		}
	case "whitelist":
		out, err := r.sh("dumpsys deviceidle whitelist +" + o.Pkg)
		return fail(out, err)
	case "compile":
		out, err := r.adb(12*time.Minute, "shell", "cmd package compile -m speed -f "+o.Pkg)
		if err != nil || !strings.Contains(out, "Success") {
			return errors.New("لم يكتمل التجهيز: " + firstLine(out, err))
		}
	}
	return nil
}

// undo يرجع القيمة الأصلية. إذا تغيّرت القيمة بعدنا من جهة أخرى يتركها ويخبر.
func (r *runner) undo(c *Change) error {
	o := c.Op
	moved := func(now string) error {
		return fmt.Errorf("القيمة تغيّرت بعد البرنامج (الآن %q)، فتركتها كما هي", now)
	}
	switch o.Kind {
	case "install":
		if !c.HadBefore {
			if r.pkgPath(o.Pkg) == "" {
				return nil
			}
			out, _ := r.adb(2*time.Minute, "uninstall", o.Pkg)
			if !strings.Contains(out, "Success") {
				return errors.New("لم يُحذف: " + lastLine(out))
			}
			return nil
		}
		out, _ := r.adb(6*time.Minute, "install", "-r", "-d", c.Backup)
		if !strings.Contains(out, "Success") {
			return errors.New("لم ترجع النسخة السابقة: " + installErr(out) + ". ملفها محفوظ في " + c.Backup)
		}
	case "uninstall":
		out, _ := r.adb(6*time.Minute, "install", "-r", c.Backup)
		if !strings.Contains(out, "Success") {
			return errors.New("لم يرجع التطبيق: " + installErr(out) + ". ملفه محفوظ في " + c.Backup)
		}
	case "prop":
		if now := r.d.prop(r.a, o.Key); now != o.Val {
			return moved(now)
		}
		return r.setprop(o.Key, c.Before)
	case "setting":
		now, _, err := r.getSetting(o.NS, o.Key)
		if err != nil {
			return err
		}
		if now != o.Val {
			return moved(now)
		}
		if !c.HadBefore {
			_, err = r.sh("settings delete " + o.NS + " " + o.Key)
			return err
		}
		_, err = r.sh("settings put " + o.NS + " " + o.Key + " " + q(c.Before))
		return err
	case "unset":
		if now, had, err := r.getSetting(o.NS, o.Key); err != nil {
			return err
		} else if had {
			return moved(now)
		}
		_, err := r.sh("settings put " + o.NS + " " + o.Key + " " + q(c.Before))
		return err
	case "appop":
		if r.pkgPath(o.Pkg) == "" {
			return nil
		}
		_, err := r.sh("appops set " + o.Pkg + " " + o.Key + " " + c.Before)
		return err
	case "grant":
		if r.pkgPath(o.Pkg) == "" {
			return nil
		}
		_, err := r.sh("pm revoke " + o.Pkg + " " + o.Key)
		return err
	case "access":
		now, _, err := r.getSetting("secure", "enabled_accessibility_services")
		if err != nil {
			return err
		}
		var keep []string // نشيل ما أضفناه فقط ونترك أي شيء أضافه غيرنا
		for _, x := range strings.Split(now, ":") {
			if x != "" && x != o.Val {
				keep = append(keep, x)
			}
		}
		return r.putAccess(strings.Join(keep, ":"))
	case "whitelist":
		if c.HadBefore || r.pkgPath(o.Pkg) == "" {
			return nil
		}
		_, err := r.sh("dumpsys deviceidle whitelist -" + o.Pkg)
		return err
	case "compile":
		if r.pkgPath(o.Pkg) == "" {
			return nil
		}
		out, err := r.adb(6*time.Minute, "shell", "cmd package compile --reset "+o.Pkg)
		if err != nil || !strings.Contains(out, "Success") {
			return errors.New("لم يرجع لوضعه العادي: " + firstLine(out, err))
		}
	}
	return nil
}
