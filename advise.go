package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
)

const no2026 = "موديل 2026 نظامه مختلف وبرمجته مقفلة من المصنع، لذلك لا ينفذ البرنامج عليه أي شيء"

// Answers إجابات أسئلة البداية.
type Answers struct {
	Goal    string   `json:"goal"`    // setup, update, restore
	Model   string   `json:"model"`   // 2023, 2024, 2025, 2026, unknown
	Phone   string   `json:"phone"`   // android, iphone, both
	Has     string   `json:"has"`     // none, dongle, carbit, box, other
	Prefer  string   `json:"prefer"`  // without, with, any
	Factory string   `json:"factory"` // yes, no, unknown: كاربلاي من الوكالة أو المصنع
	Extras  []string `json:"extras"`  // maps, cluster, steering, media, passenger, sound
}

func answersPath() string { return filepath.Join(dataDir, "answers.json") }

func loadAnswers() Answers {
	var a Answers
	if b, err := os.ReadFile(answersPath()); err == nil {
		json.Unmarshal(b, &a)
	}
	if a.check() != nil {
		return Answers{}
	}
	return a
}

func (a Answers) save() error {
	b, _ := json.Marshal(a)
	return os.WriteFile(answersPath(), b, 0o644)
}

func (a Answers) check() error {
	in := func(v string, o ...string) bool { return slices.Contains(o, v) }
	if !in(a.Goal, "setup", "update", "restore") || !in(a.Model, "2023", "2024", "2025", "2026", "unknown") {
		return errors.New("كمّل الأسئلة أولًا")
	}
	if a.Goal != "setup" {
		return nil // لا يحتاج إلا الموديل
	}
	if !in(a.Model, "2023", "2024", "2025", "2026", "unknown") || !in(a.Phone, "android", "iphone", "both") ||
		!in(a.Has, "none", "dongle", "carbit", "box", "other") || !in(a.Prefer, "without", "with", "any") || !in(a.Factory, "", "yes", "no", "unknown") {
		return errors.New("كمّل الأسئلة أولًا")
	}
	for _, x := range a.Extras {
		if !in(x, "maps", "cluster", "steering", "media", "passenger", "sound") {
			return errors.New("اختيار غير معروف")
		}
	}
	return nil
}

type Solution struct {
	For     string   `json:"for,omitempty"` // لأي جوال، إذا كان عندهم الاثنين
	Entry   string   `json:"entry"`         // اسمها في قائمة المميزات، ومنها تُؤخذ الحالة والتجارب
	Why     string   `json:"why"`
	Steps   []string `json:"steps"`
	Feature string   `json:"feature,omitempty"` // ميزة ينفذها البرنامج
	Status  string   `json:"status"`
	Proof   string   `json:"proof"`
	Risks   string   `json:"risks"`
}

type Advice struct {
	Goal     string     `json:"goal"`
	Ready    bool       `json:"ready"`    // الأسئلة مكتملة
	Runs     bool       `json:"runs"`     // البرنامج يقدر ينفذ على هذا الموديل
	Headline string     `json:"headline"` // الخلاصة في سطر
	Notes    []string   `json:"notes"`
	Best     []Solution `json:"best"`
	Others   []Solution `json:"others"`
	Picks    []string   `json:"picks"`    // مميزات تُختار تلقائيًا
	Features []string   `json:"features"` // مميزات البرنامج المناسبة
	Extras   []string   `json:"extras"`   // أسماء من القائمة تناسب ما طلبه
	Fits     []string   `json:"fits"`     // كل ما يناسب إجاباته من القائمة
}

const (
	eGAuto  = "GAuto (أندرويد أوتو)"
	eOH     = "Open Headunit (أندرويد أوتو)"
	eHUR    = "HUR أو Headunit Reloaded (أندرويد أوتو)"
	eDiPlay = "DiPlay (كاربلاي للآيفون)"
	eMPlay  = "MPlay لتوسيع كاربلاي الأصلي"
	eKit    = "AutoKit مع دنقل Carlinkit"
	eCarbit = "قطعة كاربت لينك (NCP003 أو Wizcar)"
	eBox    = "أندرويد بوكس"
	eDealer = "كاربلاي من الوكالة"
	e26CP   = "كاربلاي اللاسلكي من المصنع"
	e26Box  = "أندرويد بوكس يدعم كاربلاي اللاسلكي"
	e26Mir  = "عكس شاشة الآيفون بالسلك عبر CarbitLink"
)

var extraEntries = map[string][]string{
	"maps":      {"خرائط جوجل المعدلة لشاشة السائق", "بث GPS من الجوال", "قطعة USB GPS", "تسريع خرائط جوجل", "ياندكس نافيجيتور"},
	"cluster":   {"MConfig+", "نقل أي تطبيق لشاشة السائق", "Dashboard وMspeed لتغيير شكل العدادات", "mHUD وMonjaroDRIVE"},
	"steering":  {"MConfig+", "أزرار الدركسون للوسائط وزر SRC"},
	"media":     {"يوتيوب ويوتيوب ميوزك", "بلكس وثمانية وراديو وStremio", "بث شاشة الجوال بتطبيق AirScreen", "خدمات جوجل (microG)"},
	"passenger": {"تطبيقات على شاشة الراكب", "حافظات الشاشة: msaver وAerial Views"},
	"sound":     {"Poweramp Equalizer"},
}

// extraFeatures ما ينفذه البرنامج لكل طلب زيادة. الأول يُختار تلقائيًا إذا كان في extraPicks.
var extraFeatures = map[string][]string{
	"maps": {"app_gnss", "app_usbgps", "mock", "maps_speed"}, "sound": {"equalizer"},
	"cluster": {"app_mconfig", "app_mspeed", "app_mhud", "app_mdrive"}, "steering": {"app_mconfig"},
	"media": {"app_aurora", "app_microg"}, "passenger": {"app_msaver", "app_aerial"},
}

var extraPicks = map[string]string{"cluster": "app_mconfig", "steering": "app_mconfig", "media": "app_aurora", "sound": "app_aurora"}

func entry(name string) *Entry {
	for i := range manual {
		if manual[i].Name == name {
			return &manual[i]
		}
	}
	return nil
}

func sol(name, why, feature string, steps ...string) Solution {
	e := entry(name)
	return Solution{Entry: name, Why: why, Steps: steps, Feature: feature, Status: e.Status, Proof: e.Proof, Risks: e.Risks}
}

func (a Answers) fits(e *Entry) bool {
	if e.Years != "all" && (a.Model == "2026") != (e.Years == "new") {
		return false
	}
	if e.Phone != "" && a.Phone != "both" && a.Phone != e.Phone {
		return false
	}
	if e.Name == eMPlay && a.Factory == "no" {
		return false
	}
	if e.Needs != "" && (a.Prefer == "without" || (a.Has != "none" && a.Has != "other" && a.Has != e.Needs)) {
		return false
	}
	return true
}

func advise(a Answers) Advice {
	var r Advice
	if a.check() != nil {
		return r
	}
	r.Ready, r.Goal = true, a.Goal
	if a.Goal != "setup" {
		r.Runs = a.Model != "2026"
		for i := range manual {
			if y := manual[i].Years; y == "all" || (y == "new") == (a.Model == "2026") {
				r.Fits = append(r.Fits, manual[i].Name)
			}
		}
		r.Headline = map[string]string{"update": "تحديث التطبيقات المثبتة", "restore": "إرجاع الشاشة كما كانت"}[a.Goal]
		if !r.Runs {
			r.Notes = []string{no2026 + "."}
		}
		return r
	}
	for i := range manual {
		if a.fits(&manual[i]) {
			r.Fits = append(r.Fits, manual[i].Name)
		}
	}
	if a.Model == "2026" {
		advise2026(a, &r)
		return r
	}
	r.Runs = true
	r.Features = []string{"wifi", "install_apk"}
	android, iphone := a.Phone != "iphone", a.Phone != "android"
	for _, x := range a.Extras {
		for _, n := range extraEntries[x] {
			if !slices.Contains(r.Extras, n) {
				r.Extras = append(r.Extras, n)
			}
		}
		for _, f := range extraFeatures[x] {
			if !slices.Contains(r.Features, f) {
				r.Features = append(r.Features, f)
			}
		}
		if p := extraPicks[x]; p != "" {
			if !slices.Contains(r.Picks, p) {
				r.Picks = append(r.Picks, p)
			}
			if !slices.Contains(r.Features, p) {
				r.Features = append(r.Features, p)
			}
		}
	}
	if a.Prefer == "with" {
		withPiece(a, &r)
	} else {
		if android {
			r.Features = append(r.Features, "open_headunit", "app_gauto", "app_diauto")
			androidFree(a, &r)
		}
		if iphone {
			iphoneFree(a, &r)
		}
		r.Picks = append(r.Picks, "wifi")
		if a.Has != "none" {
			r.Notes = append(r.Notes, "خلّ قطعتك عندك احتياطًا. لا توصّلها وقت البرمجة، ولا تشغّلها مع التطبيق في نفس الوقت.")
		}
	}
	if slices.Contains(r.Picks, "app_aurora") && !slices.Contains(r.Picks, "wifi") { // المتجر يحتاج إنترنت على الشاشة
		r.Picks = append(r.Picks, "wifi")
	}
	if a.Phone == "both" {
		for i := range r.Best {
			if e := entry(r.Best[i].Entry); e.Phone == "android" {
				r.Best[i].For = "للأندرويد"
			} else if e.Phone == "iphone" {
				r.Best[i].For = "للآيفون"
			}
		}
	}
	switch a.Model {
	case "unknown":
		r.Notes = append(r.Notes, "ما حددت الموديل. الخطة لموديلات 2023 إلى 2025، والبرنامج يتأكد من الشاشة عند التوصيل ويتوقف إذا كانت مختلفة.")
	default:
		r.Notes = append(r.Notes, "طريقة البرمجة واحدة لموديلات 2023 و2024 و2025، والبرنامج يتأكد من الشاشة عند التوصيل.")
	}
	return r
}

const auto = "اضغط «اعتمد هذه الخطة»، والبرنامج ينزّل ويثبّت ويضبط."

func androidFree(a Answers, r *Advice) {
	oh := sol(eOH, "مجاني ومفتوح المصدر.", "open_headunit",
		auto, "تقترن بالجوال من شاشة السيارة، والصور تظهر لك وقتها.")
	ga := sol(eGAuto, "نسخة معدلة للمونجارو، وتعرض الخرائط على شاشة السائق والبروجيكتور.", "app_gauto",
		auto, "تشغّل نقطة اتصال السيارة على 5GHz وتنسخ اسمها وكلمة مرورها داخل GAuto.")
	hur := sol(eHUR, "الأقدم تجربة في القروب، لكنه مدفوع بنحو 20 ريال.", "app_aurora",
		"البرنامج يثبّت متجر Aurora ويفتح لك صفحة التطبيق على الشاشة، وتشتريه بحسابك.", "ثبّت WiFi Helper في الجوال.")
	if slices.Contains(a.Extras, "cluster") {
		r.Headline = "أندرويد أوتو بدون قطعة ممكن، والأنسب لك GAuto لأنك تبي شاشة السائق."
		r.Best = append(r.Best, ga)
		r.Picks = append(r.Picks, "app_gauto")
		r.Others = append(r.Others, oh, hur)
		r.Notes = append(r.Notes, "اختر GAuto أو Open Headunit وليس الاثنين، لأن لهما نفس اسم الحزمة.")
		return
	}
	r.Headline = "أندرويد أوتو بدون قطعة ممكن، وأقترح Open Headunit لأنه نجح مع كل من ذكره في القروب."
	r.Best = append(r.Best, oh)
	r.Others = append(r.Others, ga, hur)
	r.Picks = append(r.Picks, "open_headunit")
}

func iphoneFree(a Answers, r *Advice) {
	di := sol(eDiPlay, "كاربلاي لاسلكي أو سلكي بدون أي قطعة.", "app_diplay",
		auto, "شغّل نقطة اتصال السيارة على 5GHz، وأغلق واي فاي السيارة أثناء المكالمات إذا تقطع الصوت.")
	h := "كاربلاي بدون قطعة ممكن بتطبيق DiPlay."
	if a.Factory == "yes" {
		h = "عندك كاربلاي أصلًا، وDiPlay يعطيك كاربلاي لاسلكي بدون قطعة."
		r.Others = append(r.Others, sol(eMPlay, "يجعل كاربلاي الأصلي لاسلكيًا.", "install_apk", "ملفه لازم يكون عندك، لأن مطوره ينشره في تيليجرام فقط.", "ثبّت Bridge ثم Connect من «تثبيت تطبيقات من ملفات عندك»، ثم أعد تشغيل الشاشة."))
	} else if a.Model != "2023" {
		r.Others = append(r.Others, dealer())
	}
	if r.Headline != "" {
		h = "الجوالان ممكنان بدون قطعة: تطبيق للأندرويد، وDiPlay للآيفون."
	}
	r.Headline = h
	r.Best = append(r.Best, di)
	r.Features = append(r.Features, "app_diplay")
	r.Picks = append(r.Picks, "app_diplay")
}

func dealer() Solution {
	return sol(eDealer, "بدون برمجة، لكنه للآيفون وبالسلك فقط.", "", "اسأل الوكالة هل إصدار شاشتك يقبل تحديث كاربلاي.")
}

func withPiece(a Answers, r *Advice) {
	kit := sol(eKit, "يشغّل كاربلاي وأندرويد أوتو، وهو أكثر ما استخدمه القروب.", "app_autokit",
		auto, "أطفئ مفتاح ADB وأعد تشغيل الشاشة، ثم وصّل القطعة. القطعة لا تعمل والمفتاح شغال.")
	carbit := sol(eCarbit, "بدون برمجة ولا كمبيوتر.", "", "وصّل القطعة وافتح CarbitLink في الشاشة.", "تأكد أن مفتاح ADB مطفي.")
	box := sol(eBox, "جهاز أندرويد كامل للأفلام والتطبيقات.", "", "وصّل البوكس بمنفذ البيانات.")
	if a.Has == "dongle" || a.Has == "none" || a.Has == "other" {
		r.Features = append(r.Features, "app_autokit")
	}
	switch a.Has {
	case "dongle":
		r.Picks = append(r.Picks, "app_autokit")
		r.Headline = "قطعتك تحتاج تطبيق AutoKit على الشاشة، والبرنامج يثبّته."
		r.Best = append(r.Best, kit)
	case "carbit":
		r.Headline = "قطعتك تعمل بدون برمجة."
		r.Best = append(r.Best, carbit)
	case "box":
		if a.Factory == "yes" {
			r.Headline = "وصّل البوكس مباشرة، لأن سيارتك فيها كاربلاي."
		} else {
			r.Headline = "البوكس لا يعمل وحده على شاشتك، ويحتاج كاربلاي أو أندرويد أوتو أولًا."
			box.Steps = []string{"إذا كان البوكس يدعم أندرويد أوتو فثبّت HUR على الشاشة.", "إذا كان يدعم كاربلاي فقط فاحصل على كاربلاي من الوكالة، أو استخدم دنقل Carlinkit."}
			r.Others = append(r.Others, sol(eHUR, "يعطي البوكس أندرويد أوتو على الشاشة.", "app_aurora", "البرنامج يثبّت متجر Aurora ويفتح لك صفحة التطبيق، وتشتريه بحسابك."), dealer())
		}
		r.Best = append(r.Best, box)
	case "other":
		r.Headline = "نوع قطعتك يحدد الطريقة. شوف المكتوب عليها."
		kit.Why = "إذا مكتوب عليها Carlinkit أو CCPA أو CCPW أو CCPM."
		carbit.Why = "إذا مكتوب عليها NCP أو Wizcar."
		box.Why = "إذا كانت جهاز أندرويد فيه متجر تطبيقات. يحتاج كاربلاي أو أندرويد أوتو على الشاشة أولًا."
		r.Best = append(r.Best, kit, carbit, box)
	default:
		r.Headline = "إذا بتشتري قطعة فالأكثر تجربة في القروب دنقل Carlinkit مع AutoKit."
		r.Best = append(r.Best, kit)
		r.Others = append(r.Others, carbit)
	}
	r.Notes = append(r.Notes, "مشرف القروب ينصح الآن بالتطبيقات بدون قطعة. إذا قطعتك تفصل كثيرًا فغيّر إجابتك إلى «بدون قطعة» وشوف الخطة.")
}

func advise2026(a Answers, r *Advice) {
	r.Notes = append(r.Notes, no2026+".")
	box := sol(e26Box, "يفتح لك تطبيقات أندرويد بدون برمجة.", "", "تأكد قبل الشراء أن البوكس يعمل مع كاربلاي اللاسلكي. السلكي فقط لن يعمل.")
	if a.Phone != "android" {
		r.Headline = "سيارتك فيها كاربلاي لاسلكي من المصنع، فما تحتاج برمجة للآيفون."
		r.Best = append(r.Best, sol(e26CP, "موجود وجاهز في سيارتك.", "", "فعّله من إعدادات الشاشة."))
		r.Others = append(r.Others, sol(e26Mir, "يعرض شاشة الآيفون كاملة.", "", "افصل كاربلاي، وصّل السلك، ثم ادخل واي فاي السيارة وافتح CarbitLink في الجوال."))
	} else {
		r.Headline = "موديل 2026 ما فيه أندرويد أوتو، وأقرب حل بدون برمجة هو بوكس لاسلكي."
	}
	if a.Prefer == "without" {
		if a.Phone == "android" {
			r.Headline = "ما لقيت حل أندرويد أوتو بدون قطعة لموديل 2026 يقدر البرنامج ينفذه."
			r.Notes = append(r.Notes, "الموجود في القروب برمجة منفصلة بتطبيق Monji واشتراك مدفوع.")
			r.Others = append(r.Others, box)
		}
		return
	}
	if a.Has == "dongle" || a.Has == "carbit" {
		r.Notes = append(r.Notes, "عضو يملك 2026 ذكر أن أغلب القطع لا تعمل عليها.")
	}
	if a.Phone == "android" {
		r.Best = append(r.Best, box)
	} else {
		r.Others = append(r.Others, box)
	}
}
