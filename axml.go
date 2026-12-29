package main

// قارئ بسيط لملف AndroidManifest الثنائي داخل APK: يكفي لمعرفة اسم الحزمة والإصدار وأقل نظام مدعوم.

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"unicode/utf16"
)

type APKInfo struct {
	Path        string   `json:"path"`
	File        string   `json:"file"`
	Size        int64    `json:"size"`
	SHA256      string   `json:"sha256"`
	Package     string   `json:"package"`
	VersionName string   `json:"versionName"`
	VersionCode uint32   `json:"versionCode"`
	MinSDK      int      `json:"minSdk"`
	ABIs        []string `json:"abis"`
	Split       bool     `json:"split"`
	Perms       []string `json:"perms,omitempty"`
}

func (a *APKInfo) wants(perm string) bool {
	for _, p := range a.Perms {
		if p == perm {
			return true
		}
	}
	return false
}

func fileSHA256(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func readAPK(p string) (*APKInfo, error) {
	z, err := zip.OpenReader(p)
	if err != nil {
		return nil, errors.New("الملف ليس APK سليمًا")
	}
	defer z.Close()
	info := &APKInfo{Path: p, MinSDK: 1}
	abis := map[string]bool{}
	var man []byte
	for _, f := range z.File {
		if f.Name == "AndroidManifest.xml" {
			r, err := f.Open()
			if err != nil {
				return nil, err
			}
			man, err = io.ReadAll(io.LimitReader(r, 8<<20))
			r.Close()
			if err != nil {
				return nil, err
			}
		}
		if s := strings.Split(f.Name, "/"); len(s) == 3 && s[0] == "lib" && strings.HasSuffix(s[2], ".so") {
			abis[s[1]] = true
		}
	}
	if man == nil {
		return nil, errors.New("الملف لا يحتوي على AndroidManifest، فهو ليس تطبيق أندرويد (قد يكون zip أو xapk)")
	}
	for a := range abis {
		info.ABIs = append(info.ABIs, a)
	}
	sort.Strings(info.ABIs)
	if err := parseAXML(man, info); err != nil {
		return nil, err
	}
	if !validPkg(info.Package) {
		return nil, errors.New("لم أستطع قراءة اسم الحزمة من الملف")
	}
	info.SHA256, info.Size, err = fileSHA256(p)
	return info, err
}

func parseAXML(b []byte, info *APKInfo) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("تعذّرت قراءة بيانات التطبيق")
		}
	}()
	u16 := func(o int) int { return int(binary.LittleEndian.Uint16(b[o:])) }
	u32 := func(o int) uint32 { return binary.LittleEndian.Uint32(b[o:]) }
	if len(b) < 8 || u16(0) != 0x0003 {
		return errors.New("صيغة البيانات غير معروفة")
	}
	var strs []string
	str := func(i uint32) string {
		if int(i) < len(strs) {
			return strs[i]
		}
		return ""
	}
	off := u16(2)
	for off+8 <= len(b) {
		typ, hdr, size := u16(off), u16(off+2), int(u32(off+4))
		if size < 8 || off+size > len(b) {
			break
		}
		switch typ {
		case 0x0001:
			n := int(u32(off + 8))
			utf8 := u32(off+16)&0x100 != 0
			start := off + int(u32(off+20))
			for i := 0; i < n; i++ {
				p := start + int(u32(off+hdr+4*i))
				if utf8 {
					if b[p]&0x80 != 0 {
						p++
					}
					p++
					l := int(b[p])
					p++
					if l&0x80 != 0 {
						l = (l&0x7f)<<8 | int(b[p])
						p++
					}
					strs = append(strs, string(b[p:p+l]))
				} else {
					l := u16(p)
					p += 2
					if l&0x8000 != 0 {
						l = (l&0x7fff)<<16 | u16(p)
						p += 2
					}
					r := make([]uint16, l)
					for k := range r {
						r[k] = uint16(u16(p + 2*k))
					}
					strs = append(strs, string(utf16.Decode(r)))
				}
			}
		case 0x0102:
			x := off + hdr
			name := str(u32(x + 4))
			aStart, aSize, cnt := u16(x+8), u16(x+10), u16(x+12)
			for i := 0; i < cnt; i++ {
				a := x + aStart + i*aSize
				an, raw := str(u32(a+4)), u32(a+8)
				dt, data := b[a+15], u32(a+16)
				val := str(raw)
				if val == "" && dt == 0x03 {
					val = str(data)
				}
				switch name {
				case "manifest":
					switch an {
					case "package":
						info.Package = val
					case "versionName":
						info.VersionName = val
					case "versionCode":
						info.VersionCode = data
					case "split":
						info.Split = val != ""
					}
				case "uses-sdk":
					if an == "minSdkVersion" && dt >= 0x10 {
						info.MinSDK = int(data)
					}
				case "uses-permission", "uses-permission-sdk-23":
					if an == "name" && val != "" {
						info.Perms = append(info.Perms, val)
					}
				}
			}
		}
		off += size
	}
	return nil
}
