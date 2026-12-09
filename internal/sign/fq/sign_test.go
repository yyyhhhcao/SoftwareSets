// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

// Test vectors copied verbatim from openfanqie's src/sign/selftest.mjs (MIT,
// J3n5en/openfanqie). They pin the byte-exact port of the signer.

import (
	"bytes"
	"encoding/hex"
	"testing"
)

const selftestQuery = "iid=7100000000000012&device_id=7100000000000011&ac=wifi&channel=update_64&aid=8662&app_name=novelread&version_code=71332&version_name=7.1.3.32&device_platform=android&os=android&ssmix=a&device_type=25053RT47C&device_brand=Redmi&language=zh&os_api=36&os_version=16&manifest_version_code=71332&resolution=1280*2772&dpi=520&update_version_code=71332&host_abi=arm64-v8a&dragon_device_type=phone&pv_player=71332&compliance_status=0&need_personal_recommend=1&player_so_load=1&is_android_pad_screen=0&ts=1700000000&_rticket=1700000000123"

const selftestMedusaWant = "A/FTZfcZDJ/XJo9e1tubFVc+Mn3NSAAB4RWCpV+GAdaPOPbQwn0PhjBQM141diJtmyl2T/a/e9l/Ua76GAD7lVE8iO8JVM+r9GQqz4WMG82NmcW/ekCvP4DJjlf1JJA/hmAEqCjVlwTOnncyVKltrET+VgsiLXNjIiiYYC68mY2TlAoueYJlX0nN8o7fk6HZ+6oGDv9RWXiMsG691qofqdqd2w5QM3xh62u/JorQba4j6RuSXO5hZGFld7jtZwsyeEBzSRqwfepE1kpos/70xf+pOSW7JwWi1y4iGxXYB+2D98AbwiSBUMnhsk7dpEFETYaA3UzmhImgsRbIsTz7MrqlXXXjH8N/ejexnTi4Wde8IrOVNYTFKBjMlzKNgHOXFS7fjkwbq8KIWMInETK+CuiYyPPnv/KwZ1S3ImbmH7/WTQ+mIMnv6LxKIlcm080eWvXYhS00Tqcb/ywQaQzDm1eBAxc1SgDLnzwzLAPLrmDI4rDLqaAWcL6yhsqXydzBShsdZOwreQE9pHzhm3Kaw1ZdV/FLHMqIKnuGoGOOAv19acvxPext43+ckznl5fV5pIj1txHIxcgg8/fQMx0xYM9ubLBnL3lZr+x7226u1kUngjM/IFDSCsVcs3QRzyjAGo+2SWLa8Sicyiq1QsQB5Xw0KWMNlA7lA8dRmxrs2ANytt9GeELT6TZqAWwwoCRbae6aXm+j2qgybmCrmffHBE3gZWgQ8pTjpWWRedesWrwwfioLmyWqRmZRl9TgaWiJpFQZwLFz9WnDhbk8/rFeQjtPH+/my02pcdEXl2Onwwg7/iS5nhWwmKn/k378VIdufE0rFeIAKs9npH8SwAuxaT0GEiWv0AZuXppB6clslZlunKcJHHZK2g/UtbSWEodVLcYPhnFt7cZe46GeFxdSUxNb26BpkjTtwLQGqVFFlFqGb5ijjxz6BVEBpXbZVpLW0+OKFDlfKj166UTiQdk4GfWp28mwvGYFiVqlBDGw//nfsP/4n8SN"

func TestSM3Vector(t *testing.T) {
	got := hex.EncodeToString(sm3([]byte("abc")))
	want := "66c7f0f462eeedd9d1f2d46bdc10e4e24167c4875cf2f7a2297da02b8f4ba8e0"
	if got != want {
		t.Fatalf("sm3 mismatch\n got %s\nwant %s", got, want)
	}
}

func TestXGorgonVector(t *testing.T) {
	got := xGorgon(selftestQuery, []byte(`{"a":1}`), true, 1700000000, 0x1234)
	want := "84043412400154ed198c3230d5ff1364e71df6105a46126993c0"
	if got != want {
		t.Fatalf("xGorgon mismatch\n got %s\nwant %s", got, want)
	}
}

func TestHeliosVector(t *testing.T) {
	got := assembleHelios(1700000000, 2028160147)
	want := "k0TjeHB0e6z7jKrzVEdc7AgJOvAJLAmCsz9hNH7m/p6kqBmX"
	if got != want {
		t.Fatalf("helios mismatch\n got %s\nwant %s", got, want)
	}
}

func TestKeyHashVector(t *testing.T) {
	hash, seed := keyHash(medusaSignKey(), 2378451149)
	if got, want := hex.EncodeToString(hash), "1b35023431b99a949ab7b70fc50a30216076492a6229d102a7a33fa3a1104170"; got != want {
		t.Fatalf("keyHash mismatch\n got %s\nwant %s", got, want)
	}
	if got, want := hex.EncodeToString(seed), "b0dff9ff"; got != want {
		t.Fatalf("keyHash seed mismatch\n got %s\nwant %s", got, want)
	}
}

func TestXmxorVector(t *testing.T) {
	hash, _ := keyHash(medusaSignKey(), 2378451149)
	got := hex.EncodeToString(xmxor([]byte("0123456789abcdefghij"), hash))
	want := "5c69c37694106e8cbdb2e074619a1dda6c5a5a65"
	if got != want {
		t.Fatalf("xmxor mismatch\n got %s\nwant %s", got, want)
	}
}

func TestMedusaVector(t *testing.T) {
	got := assembleMedusa(
		"https://api5-normal-sinfonlineb.fqnovel.com/x/v1?aid=8662&device_id=7100000000000011&ts=1700000000",
		[]byte(`{"a":1}`),
		true,
		1700000000,
		"7100000000000011",
		"7.1.3.32",
		entropy{
			EnvLaunch:     103,
			EnvPID:        11691,
			NowSecs:       1700000000,
			MessageRandom: 1273073252,
			Random:        2378451149,
			PackedRandom:  2253366658,
		},
	)
	if got != selftestMedusaWant {
		t.Fatalf("medusa mismatch\n got %s\nwant %s", got, selftestMedusaWant)
	}
}

func TestSignPOSTGETShape(t *testing.T) {
	body := []byte(`{"series_id":"1"}`)
	pairs := [][2]string{{"aid", "8662"}}
	ent := &entropy{
		NowSecs:       1700000000,
		GorgonRandom:  0x1234,
		HeliosRandom:  1,
		MessageRandom: 1,
		Random:        1,
		PackedRandom:  1,
		EnvLaunch:     100,
		EnvPID:        10001,
	}
	post := SignPOST("/novel/player/video_detail/v1/", pairs, 1700000000123, "1", "7.3.9.32", body, ent)
	get := SignGET(pairs, 1700000000123, "1", "7.3.9.32", ent)
	stub := bytes.ToUpper([]byte(hexEncode(md5Raw(body))))
	if string(stub) != post.Headers["x-ss-stub"] {
		t.Fatalf("x-ss-stub mismatch: got %q want %q", post.Headers["x-ss-stub"], string(stub))
	}
	if post.Headers["x-gorgon"] == get.Headers["x-gorgon"] {
		t.Fatal("x-gorgon should differ between GET and POST")
	}
	if _, ok := get.Headers["x-ss-stub"]; ok {
		t.Fatal("GET must not carry x-ss-stub")
	}
	if v, ok := get.Headers["x-tt-dt"]; !ok || v != "" {
		t.Fatalf("x-tt-dt must be present and empty, got %q ok=%v", v, ok)
	}
}
