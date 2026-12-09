// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

type appChapterFixture struct {
	RegContent string   `json:"reg_content"`
	RegIV      string   `json:"reg_iv"`
	ChContent  string   `json:"ch_content"`
	ChKey      string   `json:"ch_key"`
	ChCompress string   `json:"ch_compress"`
	ChPrefix   string   `json:"ch_prefix"`
	ChParas    []string `json:"ch_paras"`
}

func loadAppFixture(t *testing.T) appChapterFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/app_chapter_fixture.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fx appChapterFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	return fx
}

// The fixture was captured 2026-12-08 from the live API via openfanqie:
// device 876729235416444 / user 0, chapter 5 of book 7143038691944959011.
func TestRegisterKeyContentRoundTrip(t *testing.T) {
	fx := loadAppFixture(t)
	raw, err := base64.StdEncoding.DecodeString(fx.RegContent)
	if err != nil {
		t.Fatalf("decode reg content: %v", err)
	}
	if string(raw[:16]) != fx.RegIV {
		t.Fatalf("iv prefix mismatch: got %q want %q", raw[:16], fx.RegIV)
	}
	key := mustHexFQ(registerContentKeyStatic)
	ct, err := aesCBCCrypt(false, key, raw[:16], raw[16:])
	if err != nil {
		t.Fatalf("decrypt reg content: %v", err)
	}
	plain, err := pkcs7Unpad(ct)
	if err != nil {
		t.Fatalf("unpad: %v", err)
	}
	if len(plain) != 16 {
		t.Fatalf("plain len = %d, want 16", len(plain))
	}
	var did int64
	for i := 0; i < 8; i++ {
		did |= int64(plain[i]) << uint(8*i)
	}
	if did != 876729235416444 {
		t.Fatalf("device id = %d, want 876729235416444", did)
	}
}

func TestRegisterKeyContentBuildShape(t *testing.T) {
	var iv [16]byte
	copy(iv[:], "0123456789abcdef")
	content, err := buildRegisterKeyContentBase64("876729235416444", "0", iv)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(content)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if string(raw[:16]) != "0123456789abcdef" {
		t.Fatalf("iv = %q", raw[:16])
	}
	key := mustHexFQ(registerContentKeyStatic)
	plain, err := aesCBCCrypt(false, key, raw[:16], raw[16:])
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	var did int64
	for i := 0; i < 8; i++ {
		did |= int64(plain[i]) << uint(8*i)
	}
	if did != 876729235416444 {
		t.Fatalf("device id = %d", did)
	}
}

func TestDecryptChapterFixture(t *testing.T) {
	fx := loadAppFixture(t)
	keyBytes, err := contentKeyBytes(fx.ChKey)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	if len(keyBytes) != 16 {
		t.Fatalf("key len = %d, want 16", len(keyBytes))
	}
	if hex.EncodeToString(keyBytes) != strings.ToLower(fx.ChKey) {
		t.Fatalf("key hex mismatch")
	}
	compress := 0
	if fx.ChCompress == "1" {
		compress = 1
	}
	plain, err := decryptChapterContent(fx.ChContent, keyBytes, compress)
	if err != nil {
		t.Fatalf("decrypt chapter: %v", err)
	}
	if !strings.HasPrefix(string(plain), fx.ChPrefix[:40]) {
		t.Fatalf("plain prefix mismatch\n got %.80q\nwant prefix %.40q", string(plain), fx.ChPrefix)
	}
	paras := appMarkupToText(string(plain))
	if len(paras) == 0 {
		t.Fatal("no paragraphs extracted")
	}
	for i, want := range fx.ChParas {
		if i >= len(paras) {
			t.Fatalf("paragraph %d missing", i)
		}
		if paras[i] != want {
			t.Fatalf("paragraph %d mismatch\n got %q\nwant %q", i, paras[i], want)
		}
	}
}
