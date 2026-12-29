package main

// قراءة بصمة شهادة التوقيع من APK، لمعرفة هل الملف الجديد من نفس جهة المثبت قبل التحديث.

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/binary"
	"encoding/hex"
	"io"
	"os"
	"strings"
)

// signer يرجع بصمة شهادة الموقّع، أو نصًا فارغًا إذا تعذّرت قراءتها.
func signer(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if c := signerBlock(f); c != nil {
		h := sha256.Sum256(c)
		return hex.EncodeToString(h[:])
	}
	if c := signerV1(path); c != nil {
		h := sha256.Sum256(c)
		return hex.EncodeToString(h[:])
	}
	return ""
}

// مقطع مسبوق بطوله (4 بايت)
func chunk(b []byte) (val, rest []byte) {
	if len(b) < 4 {
		return nil, nil
	}
	n := uint64(binary.LittleEndian.Uint32(b))
	if n > uint64(len(b)-4) {
		return nil, nil
	}
	return b[4 : 4+n], b[4+n:]
}

func signerBlock(f *os.File) []byte {
	st, err := f.Stat()
	if err != nil {
		return nil
	}
	n := min(st.Size(), 65557)
	tail := make([]byte, n)
	if _, err := f.ReadAt(tail, st.Size()-n); err != nil && err != io.EOF {
		return nil
	}
	i := bytes.LastIndex(tail, []byte("PK\x05\x06"))
	if i < 0 || i+20 > len(tail) {
		return nil
	}
	cd := int64(binary.LittleEndian.Uint32(tail[i+16:]))
	foot := make([]byte, 24)
	if cd < 32 {
		return nil
	}
	if _, err := f.ReadAt(foot, cd-24); err != nil || string(foot[8:]) != "APK Sig Block 42" {
		return nil
	}
	size := int64(binary.LittleEndian.Uint64(foot))
	if size < 24 || size > 32<<20 || cd-size < 0 {
		return nil
	}
	b := make([]byte, size-24)
	if _, err := f.ReadAt(b, cd-size); err != nil {
		return nil
	}
	found := map[uint32][]byte{}
	for len(b) >= 12 {
		l := binary.LittleEndian.Uint64(b)
		if l < 4 || l > uint64(len(b)-8) {
			break
		}
		found[binary.LittleEndian.Uint32(b[8:])] = b[12 : 8+l]
		b = b[8+l:]
	}
	for _, id := range []uint32{0xf05368c0, 0x7109871a} { // v3 ثم v2، بترتيب أندرويد 9
		signers, _ := chunk(found[id])
		s, _ := chunk(signers)
		data, _ := chunk(s)
		_, rest := chunk(data) // البصمات
		certs, _ := chunk(rest)
		if c, _ := chunk(certs); len(c) > 0 {
			return c
		}
	}
	return nil
}

func signerV1(path string) []byte {
	z, err := zip.OpenReader(path)
	if err != nil {
		return nil
	}
	defer z.Close()
	for _, f := range z.File {
		u := strings.ToUpper(f.Name)
		if !strings.HasPrefix(u, "META-INF/") || !(strings.HasSuffix(u, ".RSA") || strings.HasSuffix(u, ".DSA") || strings.HasSuffix(u, ".EC")) {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return nil
		}
		b, err := io.ReadAll(io.LimitReader(r, 1<<20))
		r.Close()
		if err != nil {
			return nil
		}
		var ci struct {
			Type    asn1.ObjectIdentifier
			Content asn1.RawValue `asn1:"explicit,tag:0"`
		}
		if _, err := asn1.Unmarshal(b, &ci); err != nil {
			return nil
		}
		rest := ci.Content.Bytes
		var seq asn1.RawValue
		if _, err := asn1.Unmarshal(rest, &seq); err != nil {
			return nil
		}
		for in := seq.Bytes; len(in) > 0; {
			var v asn1.RawValue
			if in, err = asn1.Unmarshal(in, &v); err != nil {
				return nil
			}
			if v.Class == asn1.ClassContextSpecific && v.Tag == 0 { // certificates
				var c asn1.RawValue
				if _, err := asn1.Unmarshal(v.Bytes, &c); err == nil {
					return c.FullBytes
				}
			}
		}
	}
	return nil
}
