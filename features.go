package main

import (
	"errors"
	"fmt"
)

const provenFirmware = "20.24.10.23024.41151"

const (
	ohURL    = "https://github.com/andreknieriem/open-headunit/releases/download/v.4.0.0/com.andrerinas.headunitrevived_4.0.0.apk"
	ohSHA    = "5e6ac16c528d06a26b6ce764cf56a6e26dc72b70d45a4df1e64239c74e0db908"
	ohPkg    = "com.andrerinas.headunitrevived"
	ohFile   = "open-headunit-4.0.0.apk"
	wifiProp = "persist.service.wifi.ipcp"
	mockOp   = "android:mock_location"
)

// تطبيقات معروفة من شروحات القروب، تُستخدم لعرض الاسم فقط.
var knownApps = map[string]string{
	ohPkg:                         "Open Headunit (أندرويد أوتو)",
	"gb.xxy.hr":                   "Headunit Reloaded (HUR)",
	"com.arlosoft.macrodroid":     "MacroDroid",
	"de.pilablu.gpsconnector":     "GPS Connector",
	"com.ryanandbrenda.gpstether": "GPS Tether",
	"usb.gps":                     "UsbGps4Droid (نسخة القروب)",
	"org.broeuschmeul.android.gps.usb.provider": "UsbGps4Droid",
	"com.maxmpz.equalizer":                      "Poweramp Equalizer",
	"bt.gps":                                    "BT GPS (نسخة القروب)",
	"com.google.android.apps.maps":              "خرائط جوجل",
	"com.aurora.store":                          "Aurora Store",
	"org.telegram.messenger":                    "Telegram",
	"org.telegram.messenger.web":                "Telegram",
}

// Param خيار يحدده المستخدم للميزة.
type Param struct {
	Kind    string   `json:"kind"` // apk, pkg
	Label   string   `json:"label"`
	Choices []string `json:"choices,omitempty"` // أسماء الحزم المقبولة
}

type Feature struct {
	ID     string   `json:"id"`
	Group  string   `json:"group"`
	Name   string   `json:"name"`
	What   string   `json:"what"`
	Status string   `json:"status"` // proven, mixed, claimed
	Proof  string   `json:"proof"`
	Risk   string   `json:"risk"` // low, mid
	Risks  string   `json:"risks"`
	Undo   string   `json:"undo"`
	After  []string `json:"after,omitempty"`
	Param  *Param   `json:"param,omitempty"`
	Reboot bool     `json:"reboot,omitempty"`
	Hidden bool     `json:"hidden,omitempty"` // خطوات الإرجاع، تظهر في صفحتها فقط
	Strict bool     `json:"strict,omitempty"` // تحتاج تأكيدًا إضافيًا إذا اختلف إصدار الشاشة
	plan   func(d *Device, pkg string, apk *APKInfo) ([]Op, error)
}

const (
	accBoot = "org.broeuschmeul.android.gps.usb.provider/org.broeuschmeul.android.gps.usb.provider.service.BootService"
)

var macroAcc = []string{
	"com.arlosoft.macrodroid/com.arlosoft.macrodroid.triggers.services.MacroDroidAccessibilityServiceJellyBean",
	"com.arlosoft.macrodroid/com.arlosoft.macrodroid.triggers.services.VolumeButtonAccessibilityService",
	"com.arlosoft.macrodroid/com.arlosoft.macrodroid.action.services.UIInteractionAccessibilityService",
}

func accOn() Op {
	return Op{Kind: "setting", NS: "secure", Key: "accessibility_enabled", Val: "1", Desc: "تشغيل صلاحيات الوصول"}
}

func wifiOp() Op {
	return Op{Kind: "prop", Key: wifiProp, Val: "false", Desc: "تفعيل وحدة الواي فاي في الشاشة"}
}

func checkAPK(d *Device, apk *APKInfo) error {
	if apk == nil {
		return errors.New("اختر ملف APK أولًا")
	}
	if apk.Split {
		return errors.New("هذا جزء من تطبيق مقسّم. تحتاج ملف APK كامل")
	}
	if d.SDK > 0 && apk.MinSDK > d.SDK {
		return fmt.Errorf("التطبيق يحتاج أندرويد أحدث (SDK %d) والشاشة SDK %d", apk.MinSDK, d.SDK)
	}
	if len(apk.ABIs) > 0 && len(d.ABIs) > 0 {
		ok := false
		for _, a := range apk.ABIs {
			for _, b := range d.ABIs {
				ok = ok || a == b
			}
		}
		if !ok {
			return errors.New("التطبيق لا يدعم معالج الشاشة")
		}
	}
	return nil
}

var features = []Feature{
	{
		ID: "wifi", Group: "الأساس", Name: "تفعيل الواي فاي في الشاشة",
		What:   "يشغّل وحدة الواي فاي المقفلة من المصنع. تحتاجه كل التطبيقات التي تستخدم الإنترنت، وأندرويد أوتو اللاسلكي.",
		Status: "proven", Proof: "7 أعضاء على الأقل أكدوا أنها اشتغلت، و8 واجهوا مشكلة وأغلبها من نقص إعادة التشغيل أو كتابة الأمر. وصفها أيضًا مصدران روسيان على GitHub.",
		Risk: "low", Risks: "قيمة واحدة في إعدادات النظام، ولا يلمس ملفات النظام. إعادة ضبط المصنع ترجعها.",
		Undo: "يرجع القيمة الأصلية التي قرأها قبل التغيير.", Reboot: true, Strict: true,
		After: []string{"بعد إعادة التشغيل افتح «إعدادات الواي فاي» من صفحة التراجع والتطبيقات، وشغّل الواي فاي."},
		plan:  func(d *Device, _ string, _ *APKInfo) ([]Op, error) { return []Op{wifiOp()}, nil },
	},
	{
		ID: "open_headunit", Group: "أندرويد أوتو بدون قطعة", Name: "أندرويد أوتو بتطبيق Open Headunit",
		What:   "يثبّت تطبيقًا مفتوح المصدر يشغّل أندرويد أوتو على شاشة السيارة نفسها، لاسلكيًا أو بالسلك، بدون الدنقل.",
		Status: "proven", Proof: "عضوان في القروب شغّلوه، ومالك مونجارو 2024 وثّق نجاحه على GitHub بإصدار 20.24.10.23024.41151. لم أجد تجربة موثقة على إصدار آخر.",
		Risk: "low", Risks: "التطبيق ينفصل أحيانًا، وزر التشغيل والإيقاف في الدركسون لا يصل إليه. إذا عندك DiAuto أو GAuto فاحذفه أولًا لأن لها نفس اسم الحزمة.",
		Undo: "يحذف التطبيق إذا لم يكن موجودًا من قبل، أو يرجع نسختك السابقة.", Strict: true,
		After: []string{
			"احذف اقتران البلوتوث القديم من الجوال ومن السيارة.",
			"افتح Open Headunit على الشاشة ووافق على الصلاحيات، واترك الوضع Native وWiFi Direct.",
			"من الجوال: إعدادات أندرويد أوتو، ثم توصيل سيارة، ثم اقترن بالبلوتوث من هناك.",
			"إذا الجوال عليه VPN فاستثنِ منه أندرويد أوتو وخدمات Google Play.",
		},
		plan: func(d *Device, _ string, _ *APKInfo) ([]Op, error) {
			if !ohReady() {
				return nil, errors.New("نزّل ملف التطبيق أولًا")
			}
			return append([]Op{{Kind: "install", Pkg: ohPkg, APK: ohPath(), All: true, Desc: "تثبيت Open Headunit 4.0.0"}}, headunitOps()...), nil
		},
	},
	{
		ID: "install_apk", Group: "تثبيت التطبيقات", Name: "تثبيت تطبيقات من ملفات عندك",
		What:   "اختر ملف APK واحدًا أو أكثر، مثل GAuto أو DiPlay أو MConfig+ أو تيليجرام. يفحص كل ملف قبل تثبيته.",
		Status: "proven", Proof: "هذه الطريقة الأساسية في القروب منذ 2023، ويستخدمها أغلب الأعضاء.",
		Risk: "low", Risks: "الخطر من الملف نفسه. نزّل من صفحة المطور إذا وُجدت. تطبيقات القروب المعدلة لا يستطيع البرنامج أن يحكم على سلامتها.",
		Undo:  "يحذف التطبيق، أو يرجع نسختك السابقة إذا كان مثبتًا من قبل.",
		Param: &Param{Kind: "apk", Label: "ملف التطبيق"},
		plan: func(d *Device, _ string, a *APKInfo) ([]Op, error) {
			o := []Op{{Kind: "install", Pkg: a.Package, APK: a.Path, Desc: "تثبيت " + a.File + " (" + a.Package + ")"}}
			if a.Package == ohPkg { // GAuto وDiAuto مبنيان على Open Headunit ويحتاجان نفس الصلاحيات
				o = append(o, headunitOps()...)
			}
			return o, nil
		},
	},
	{
		ID: "mock", Group: "الخرائط وGPS", Name: "السماح لتطبيق GPS بتحديد موقع السيارة",
		What:   "السيارة بدون GPS للتطبيقات. هذا يسمح لتطبيق يقرأ من قطعة USB أو من جوالك أن يعطي الموقع للخرائط.",
		Status: "mixed", Proof: "4 أعضاء نجحت معهم مع قطعة USB أو بث من الجوال، وعضوان لم تشتغل القطعة معهم.",
		Risk: "low", Risks: "تطبيقات الخرائط ستصدق موقع التطبيق الذي تختاره. اختر تطبيقًا واحدًا فقط.",
		Undo:  "يرجع الصلاحية كما كانت.",
		Param: &Param{Kind: "pkg", Label: "تطبيق GPS", Choices: []string{"usb.gps", "org.broeuschmeul.android.gps.usb.provider", "de.pilablu.gpsconnector", "com.ryanandbrenda.gpstether", "bt.gps"}},
		After: []string{"افتح تطبيق GPS على الشاشة وشغّل الخدمة. إذا القطعة لم تظهر فشغّل الخدمة وأوقفها ثلاث مرات."},
		plan: func(d *Device, p string, _ *APKInfo) ([]Op, error) {
			o := []Op{{Kind: "appop", Pkg: p, Key: mockOp, Val: "allow", Desc: "السماح للتطبيق بتحديد الموقع"}}
			if p == "org.broeuschmeul.android.gps.usb.provider" {
				o = append(o, Op{Kind: "access", Pkg: p, Val: accBoot, Desc: "تشغيل خدمة GPS مع بداية الشاشة"}, accOn())
			}
			return o, nil
		},
	},
	{
		ID: "maps_speed", Group: "الخرائط وGPS", Name: "تسريع خرائط جوجل",
		What:   "يجهّز التطبيق مرة واحدة فيفتح أسرع. يأخذ من دقيقتين إلى خمس.",
		Status: "claimed", Proof: "نشرها مشرف القروب في ديسمبر 2026 مع طريقة الرجوع، ولم أجد عضوًا آخر كتب نتيجته.",
		Risk: "low", Risks: "لا يغيّر التطبيق ولا بياناته. يلغيه أي تحديث للخرائط.",
		Undo:  "يرجع التطبيق لوضعه العادي.",
		Param: &Param{Kind: "pkg", Label: "التطبيق", Choices: []string{"com.google.android.apps.maps"}},
		plan: func(d *Device, p string, _ *APKInfo) ([]Op, error) {
			return []Op{{Kind: "compile", Pkg: p, Desc: "تجهيز خرائط جوجل (دقيقتان إلى خمس)"}}, nil
		},
	},
	{
		ID: "macrodroid", Group: "صلاحيات متقدمة", Name: "صلاحيات MacroDroid الكاملة",
		What:   "يعطي MacroDroid صلاحية الوصول وتغيير الإعدادات حتى تعمل الماكروز، مثل زر الرجوع العائم.",
		Status: "claimed", Proof: "الأوامر من مصدر روسي على GitHub، وملف القروب يطبق نفس الصلاحيات. كثير يستخدمون الماكروز، لكن لم أجد تأكيدًا صريحًا للأوامر.",
		Risk: "mid", Risks: "التطبيق يقدر بعدها يقرأ الشاشة ويغيّر إعداداتها. لا تعطها لنسخة معدلة من التطبيق.",
		Undo:  "يسحب الصلاحيات التي أضافها فقط، ولا يلمس صلاحيات التطبيقات الأخرى.",
		Param: &Param{Kind: "pkg", Label: "التطبيق", Choices: []string{"com.arlosoft.macrodroid"}},
		plan: func(d *Device, p string, _ *APKInfo) ([]Op, error) {
			o := []Op{{Kind: "grant", Pkg: p, Key: "android.permission.WRITE_SECURE_SETTINGS", Desc: "السماح بتغيير إعدادات النظام"}}
			for i, c := range macroAcc {
				o = append(o, Op{Kind: "access", Pkg: p, Val: c, Desc: fmt.Sprintf("صلاحية الوصول %d من %d", i+1, len(macroAcc))})
			}
			return append(o, accOn()), nil
		},
	},
	{
		ID: "equalizer", Group: "صلاحيات متقدمة", Name: "تفعيل Poweramp Equalizer على كل الأصوات",
		What:   "يسمح للإيكولايزر أن يضبط صوت التطبيقات المثبتة على الشاشة.",
		Status: "mixed", Proof: "عضوان مدحوا تحسن الصوت، وعضو ذكر تشويشًا مع يوتيوب حتى تنضبط الإعدادات.",
		Risk: "low", Risks: "قد يشوش الصوت إذا رفعت المستويات كثيرًا.",
		Undo:  "يسحب الصلاحية.",
		Param: &Param{Kind: "pkg", Label: "التطبيق", Choices: []string{"com.maxmpz.equalizer"}},
		plan: func(d *Device, p string, _ *APKInfo) ([]Op, error) {
			return []Op{{Kind: "grant", Pkg: p, Key: "android.permission.DUMP", Desc: "السماح للإيكولايزر بمعرفة التطبيق الذي يشغّل الصوت"}}, nil
		},
	},
	{
		ID: "devopts", Group: "صلاحيات متقدمة", Name: "إظهار خيارات المطور",
		What:   "يظهر قائمة خيارات المطور في إعدادات أندرويد على الشاشة بدون كلمة مرور.",
		Status: "claimed", Proof: "كررها مشرف القروب أكثر من مرة وتوجد في أدوات القروب، ولم أجد عضوًا كتب نتيجته صراحة.",
		Risk: "low", Risks: "الإظهار نفسه آمن، لكن لا تغيّر خيارًا لا تعرفه من القائمة.",
		Undo: "يخفي القائمة كما كانت.",
		plan: func(d *Device, _ string, _ *APKInfo) ([]Op, error) {
			return []Op{{Kind: "setting", NS: "global", Key: "development_settings_enabled", Val: "1", Desc: "إظهار خيارات المطور"}}, nil
		},
	},
	{
		ID: "bars", Group: "إصلاح مشاكل", Name: "إرجاع شريط الحالة إذا اختفى",
		What:   "إذا اختفى شريط الحالة أو التنقل بعد تطبيق ملء الشاشة وبقي مخفيًا، يرجعه.",
		Status: "claimed", Proof: "كتبها مشرف القروب لعضو طلبها، ولم يكتب العضو النتيجة.",
		Risk: "low", Risks: "يلغي أي إعداد ملء شاشة موجود لكل التطبيقات.",
		Undo: "يرجع الإعداد السابق.",
		plan: func(d *Device, _ string, _ *APKInfo) ([]Op, error) {
			return []Op{{Kind: "setting", NS: "global", Key: "policy_control", Val: "null*", Desc: "إلغاء إخفاء الأشرطة"}}, nil
		},
	},
}

func init() { features = append(features, restoreFeatures...) }

// خطوات ترجع الشاشة لوضع المصنع حتى لو لم يكن البرنامج هو من غيّرها.
var restoreFeatures = []Feature{
	{
		ID: "remove", Hidden: true, Name: "حذف تطبيق", Status: "proven",
		Risk: "mid", Risks: "تنحذف إعدادات التطبيق وحسابه معه. يحفظ البرنامج ملف التطبيق فقط.",
		Undo:  "يعيد تثبيت نفس الملف، لكن بدون إعداداته السابقة.",
		Param: &Param{Kind: "anypkg"},
		plan: func(d *Device, p string, _ *APKInfo) ([]Op, error) {
			n := knownApps[p]
			if n == "" {
				n = p
			}
			return []Op{{Kind: "uninstall", Pkg: p, Desc: "حذف " + n + " بعد حفظ نسخة منه"}}, nil
		},
	},
	{
		ID: "fac_wifi", Hidden: true, Name: "إرجاع قفل الواي فاي كما في المصنع", Status: "proven",
		Risk: "low", Risks: "يتوقف واي فاي الشاشة، ومعه التطبيقات التي تعتمد عليه.",
		Undo: "يرجع القيمة التي كانت قبله.", Reboot: true,
		plan: func(*Device, string, *APKInfo) ([]Op, error) {
			return []Op{{Kind: "prop", Key: wifiProp, Val: "true", Desc: "إرجاع قفل الواي فاي"}}, nil
		},
	},
	{
		ID: "fac_dev", Hidden: true, Name: "إخفاء خيارات المطور", Status: "claimed",
		Risk: "low", Risks: "لا توجد.",
		Undo: "يظهر القائمة من جديد.",
		plan: func(*Device, string, *APKInfo) ([]Op, error) {
			return []Op{{Kind: "unset", NS: "global", Key: "development_settings_enabled", Desc: "إخفاء خيارات المطور"}}, nil
		},
	},
	{
		ID: "fac_bars", Hidden: true, Name: "إلغاء إعداد ملء الشاشة", Status: "claimed",
		Risk: "low", Risks: "لا توجد.",
		Undo: "يرجع الإعداد السابق.",
		plan: func(*Device, string, *APKInfo) ([]Op, error) {
			return []Op{{Kind: "unset", NS: "global", Key: "policy_control", Desc: "إلغاء إعداد ملء الشاشة"}}, nil
		},
	},
}

func headunitOps() []Op {
	return []Op{
		{Kind: "whitelist", Pkg: ohPkg, Desc: "السماح له بالعمل في الخلفية"},
		{Kind: "appop", Pkg: ohPkg, Key: "SYSTEM_ALERT_WINDOW", Val: "allow", Desc: "السماح له بالظهور فوق التطبيقات"},
	}
}
