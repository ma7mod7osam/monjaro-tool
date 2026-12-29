package main

import (
	_ "embed"
	"encoding/json"
)

//go:embed catalog.json
var catalogJSON []byte

type Entry struct {
	Section string `json:"section"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	How     string `json:"how"` // auto, store, file, hand, no
	What    string `json:"what"`
	Method  string `json:"method"`
	Proof   string `json:"proof"`
	Risks   string `json:"risks"`
	Ref     string `json:"ref"`
	Years   string `json:"years"` // old = 2023 إلى 2025، new = 2026
	Phone   string `json:"phone"` // android, iphone, أو فارغ للجميع
	Needs   string `json:"needs"` // dongle, carbit, box
	Tally   string `json:"tally"` // كم نجحت معه وكم لا
	Play    []Play `json:"play"`  // تطبيقات أصلية تُفتح في متجر الشاشة
	Why     string `json:"why"`   // لماذا لا ينزّله البرنامج
	App     string `json:"needsApp"`
}

type Left struct {
	Name string `json:"name"`
	Why  string `json:"why"`
}

type Play struct {
	Name string `json:"name"`
	Pkg  string `json:"pkg"`
}

var manual []Entry
var excluded []Left

func loadCatalog() {
	var c struct {
		Manual   []Entry
		Excluded []Left
	}
	if err := json.Unmarshal(catalogJSON, &c); err != nil {
		panic(err)
	}
	manual, excluded = c.Manual, c.Excluded
}
