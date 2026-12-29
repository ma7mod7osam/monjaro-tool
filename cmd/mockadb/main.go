// mockadb يحل محل adb.exe في اختبار الملف التنفيذي. الحالة محفوظة في ملف JSON.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"monjaro/sim"
)

func main() {
	p := os.Getenv("MOCK_ADB_STATE")
	c := sim.New()
	if b, err := os.ReadFile(p); err == nil {
		json.Unmarshal(b, c)
	}
	c.APKPkg = func(f string) string {
		if strings.Contains(f, "open-headunit") {
			return "com.andrerinas.headunitrevived"
		}
		return ""
	}
	out, err := c.Run(os.Args[1:]...)
	b, _ := json.MarshalIndent(c, "", " ")
	os.WriteFile(p, b, 0o644)
	fmt.Println(strings.ReplaceAll(out, "\n", "\r\n"))
	if err != nil {
		os.Exit(1)
	}
}
