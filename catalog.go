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
	How     string `json:"how"` // auto, file, hand, no
	What    string `json:"what"`
	Method  string `json:"method"`
	Proof   string `json:"proof"`
	Risks   string `json:"risks"`
	Ref     string `json:"ref"`
	Years   string `json:"years"` // old = 2023 إلى 2025، new = 2026
	Phone   string `json:"phone"` // android, iphone, أو فارغ للجميع
	Needs   string `json:"needs"` // dongle, carbit, box
}

type Left struct {
	Name string `json:"name"`
	Why  string `json:"why"`
}

type Latest struct {
	Name string `json:"name"`
	Ver  string `json:"ver"`
	Ref  string `json:"ref"`
}

var latest []Latest
var manual []Entry
var excluded []Left

func init() {
	var c struct {
		Manual   []Entry
		Excluded []Left
		Latest   []Latest
	}
	if err := json.Unmarshal(catalogJSON, &c); err != nil {
		panic(err)
	}
	manual, excluded, latest = c.Manual, c.Excluded, c.Latest
}
