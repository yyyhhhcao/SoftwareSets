package hgsign

import (
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func testDevicePairs(withTicketSlot bool) [][2]string {
	pairs := [][2]string{
		{"aid", "8662"},
		{"device_type", "23127PN0CC"},
		{"device_brand", "Xiaomi"},
		{"os_version", "14"},
		{"version_name", "7.4.5.32"},
	}
	if withTicketSlot {
		pairs = append(pairs, [2]string{"_rticket", ""})
	}
	pairs = append(pairs,
		[2]string{"device_id", "7100000000000001"},
		[2]string{"iid", "7100000000000002"},
	)
	return pairs
}

func extractMedusaV5SealFlags(t *testing.T, medusa string, ts uint32) [8]byte {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(medusa)
	if err != nil {
		t.Fatalf("x-medusa base64 decode failed: %v", err)
	}
	if len(raw) < 25+258 {
		t.Fatalf("x-medusa too short: %d bytes", len(raw))
	}
	wantPrefix := concat(le32(medusaV5Version), playbackV5Magic)
	for i := range wantPrefix {
		wantPrefix[i] ^= byte(ts >> (uint(i&3) * 8))
	}
	if !strings.EqualFold(hex.EncodeToString(raw[:20]), hex.EncodeToString(wantPrefix)) {
		t.Fatalf("x-medusa prefix mismatch for ts=%d", ts)
	}
	out := raw[25:]
	rndKey := uint32(raw[20]) | uint32(raw[21])<<8 | uint32(out[len(out)-2])<<16 | uint32(out[len(out)-1])<<24
	_, seed := keyHash(playbackV5SignKey, rndKey)
	transformed := out[9 : len(out)-2]
	var flags [8]byte
	for k := range flags {
		idx := len(transformed) - 1 - k
		flags[k] = transformed[idx] ^ seed[(^idx)&3]
	}
	return flags
}

func TestSignPlaybackV5BodyAndBodyless(t *testing.T) {
	const nowMillis int64 = 1_794_000_000_123
	wantTS := uint32(nowMillis / 1000)
	wantKhronos := strconv.FormatUint(uint64(wantTS), 10)
	prof := DefaultPlaybackProfile()

	pairsWithSlot := testDevicePairs(true)
	body := []byte(`{"item_id":"7543196048185887806"}`)
	query, headers, err := SignPlaybackV5(pairsWithSlot, nowMillis, body, prof, nil)
	if err != nil {
		t.Fatalf("SignPlaybackV5(body) error: %v", err)
	}
	if pairsWithSlot[5][1] != "" {
		t.Fatalf("SignPlaybackV5 mutated caller pairs slice: %v", pairsWithSlot[5])
	}
	if !strings.Contains(query, "version_name=7.4.5.32&_rticket=") || !strings.HasSuffix(query, "&device_id=7100000000000001&iid=7100000000000002") {
		t.Fatalf("query did not fill _rticket in place: %s", query)
	}
	if strings.Count(query, "_rticket=") != 1 {
		t.Fatalf("expected 1 _rticket, got query: %s", query)
	}
	if strings.Contains(query, "ts=") {
		t.Fatalf("V5 query must not contain ts=: %s", query)
	}
	if headers["x-khronos"] != wantKhronos {
		t.Fatalf("x-khronos = %q, want %q", headers["x-khronos"], wantKhronos)
	}
	if headers["x-helios"] == "" || headers["x-medusa"] == "" {
		t.Fatalf("missing x-helios or x-medusa: %v", headers)
	}
	if gotFlags := extractMedusaV5SealFlags(t, headers["x-medusa"], wantTS); gotFlags != ([8]byte{}) {
		t.Fatalf("default profile x-medusa flags = %x, want all zeros", gotFlags)
	}
	if headers["Content-Type"] != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want application/json; charset=utf-8", headers["Content-Type"])
	}
	sum := md5.Sum(body)
	if wantStub := strings.ToUpper(hex.EncodeToString(sum[:])); headers["x-ss-stub"] != wantStub {
		t.Fatalf("x-ss-stub = %q, want %q", headers["x-ss-stub"], wantStub)
	}

	pairsNoSlot := testDevicePairs(false)
	qGet, hGet, err := SignPlaybackV5(pairsNoSlot, nowMillis, nil, prof, nil)
	if err != nil {
		t.Fatalf("SignPlaybackV5(nil body) error: %v", err)
	}
	if !strings.Contains(qGet, "&iid=7100000000000002&_rticket=") || strings.Count(qGet, "_rticket=") != 1 {
		t.Fatalf("expected appended _rticket, got query: %s", qGet)
	}
	if strings.Contains(qGet, "ts=") {
		t.Fatalf("V5 GET query must not contain ts=: %s", qGet)
	}
	if hGet["x-khronos"] != wantKhronos || hGet["x-helios"] == "" || hGet["x-medusa"] == "" {
		t.Fatalf("missing core V5 headers on bodyless GET: %v", hGet)
	}
	if _, ok := hGet["Content-Type"]; ok {
		t.Fatalf("bodyless GET must omit Content-Type, got %q", hGet["Content-Type"])
	}
	if _, ok := hGet["x-ss-stub"]; ok {
		t.Fatalf("bodyless GET must omit x-ss-stub, got %q", hGet["x-ss-stub"])
	}
}

func TestSignPlaybackV5RespectsProfileFlagsAndStatus(t *testing.T) {
	const nowMillis int64 = 1_794_000_000_123
	ts := uint32(nowMillis / 1000)
	pairs := testDevicePairs(true)
	body := []byte(`{"item_id":"1"}`)
	ent := fixedEntropy

	status369 := int64(369)
	status377 := int64(377)
	status0 := int64(0)

	customFlags := [8]byte{0x04, 0x04}
	zeroProf := DefaultPlaybackProfile()
	customProf := SignProfile{Flags: customFlags, Status: &status369}

	_, hZero, err := SignPlaybackV5(pairs, nowMillis, body, zeroProf, &ent)
	if err != nil {
		t.Fatalf("zero profile failed: %v", err)
	}
	_, hCustom, err := SignPlaybackV5(pairs, nowMillis, body, customProf, &ent)
	if err != nil {
		t.Fatalf("custom profile failed: %v", err)
	}
	if hZero["x-medusa"] == hCustom["x-medusa"] {
		t.Fatal("distinct profile flags produced identical x-medusa")
	}
	if got := extractMedusaV5SealFlags(t, hZero["x-medusa"], ts); got != ([8]byte{}) {
		t.Fatalf("zero profile sealed flags = %x, want 0000000000000000", got)
	}
	if got := extractMedusaV5SealFlags(t, hCustom["x-medusa"], ts); got != customFlags {
		t.Fatalf("custom profile sealed flags = %x, want %x", got, customFlags)
	}

	emuDefault := SignProfile{Emulator: true}
	emu369 := SignProfile{Emulator: true, Status: &status369}
	emu377 := SignProfile{Emulator: true, Status: &status377}
	emu0 := SignProfile{Emulator: true, Status: &status0}
	emuOverride := SignProfile{
		Emulator: true,
		Status:   &status369,
		EnvOverride: func(e MedusaEnv) MedusaEnv {
			e.UnH++
			return e
		},
	}

	_, hEmuDefault, err := SignPlaybackV5(pairs, nowMillis, body, emuDefault, &ent)
	if err != nil {
		t.Fatal(err)
	}
	_, hEmu369, err := SignPlaybackV5(pairs, nowMillis, body, emu369, &ent)
	if err != nil {
		t.Fatal(err)
	}
	_, hEmu377, err := SignPlaybackV5(pairs, nowMillis, body, emu377, &ent)
	if err != nil {
		t.Fatal(err)
	}
	_, hEmu0, err := SignPlaybackV5(pairs, nowMillis, body, emu0, &ent)
	if err != nil {
		t.Fatal(err)
	}
	_, hEmuOverride, err := SignPlaybackV5(pairs, nowMillis, body, emuOverride, &ent)
	if err != nil {
		t.Fatal(err)
	}
	if hEmuDefault["x-medusa"] != hEmu369["x-medusa"] {
		t.Fatal("nil Status did not default to 369")
	}
	if got := extractMedusaV5SealFlags(t, hEmuDefault["x-medusa"], ts); got != ([8]byte{}) {
		t.Fatalf("Emulator:true with zero Flags sealed %x, want all zeros", got)
	}
	if hEmu369["x-medusa"] == hEmu377["x-medusa"] {
		t.Fatal("Status 377 produced identical x-medusa to Status 369")
	}
	if hEmu369["x-medusa"] == hEmu0["x-medusa"] {
		t.Fatal("explicit Status 0 produced identical x-medusa to Status 369")
	}
	if hEmu369["x-medusa"] == hEmuOverride["x-medusa"] {
		t.Fatal("EnvOverride had no effect on x-medusa")
	}

	const wantInstall int64 = 1_750_000_000_000
	var observedInstall int64
	installProf := SignProfile{
		InstallMs: wantInstall,
		EnvOverride: func(e MedusaEnv) MedusaEnv {
			if e.Device != nil {
				observedInstall = e.Device.InstallMillis
			}
			return e
		},
	}
	if _, _, err := SignPlaybackV5(pairs, nowMillis, body, installProf, &ent); err != nil {
		t.Fatal(err)
	}
	if observedInstall != wantInstall {
		t.Fatalf("InstallMs override = %d, want %d", observedInstall, wantInstall)
	}

	profiles := []SignProfile{
		DefaultPlaybackProfile(),
		{Flags: [8]byte{0x04, 0x04}, Status: &status369},
		{Flags: [8]byte{0x08, 0x00}, Status: &status377, Emulator: true},
	}
	var wg sync.WaitGroup
	for g := 0; g < 12; g++ {
		prof := profiles[g%len(profiles)]
		wg.Add(1)
		go func(p SignProfile) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				_, h, err := SignPlaybackV5(pairs, nowMillis, body, p, nil)
				if err != nil {
					t.Errorf("concurrent SignPlaybackV5 failed: %v", err)
					return
				}
				if got := extractMedusaV5SealFlags(t, h["x-medusa"], ts); got != p.Flags {
					t.Errorf("concurrent flags mismatch: got %x, want %x", got, p.Flags)
					return
				}
			}
		}(prof)
	}
	wg.Wait()
}

func TestSignPlaybackLegacyProducesArgusLadonAndRespectsProfile(t *testing.T) {
	const nowMillis int64 = 1_794_000_000_123
	pairs := testDevicePairs(false)
	body := []byte(`{"req_type":1,"video_id":"7543196048185887806"}`)
	ent := fixedEntropy

	status369 := int64(369)
	cases := []struct {
		name string
		prof SignProfile
	}{
		{name: "default", prof: DefaultPlaybackProfile()},
		{name: "custom_flags", prof: SignProfile{Flags: [8]byte{0x04, 0x04}, Status: &status369}},
	}

	var gorgons []string
	for _, tc := range cases {
		query, headers := SignPlaybackLegacy("/novel/player/video_model/v1/", pairs, nowMillis, "7100000000000001", "7.4.5.32", body, tc.prof, &ent)
		if !strings.Contains(query, "&ts=") || !strings.Contains(query, "&_rticket=") {
			t.Fatalf("%s: legacy query missing ts/_rticket: %s", tc.name, query)
		}
		if headers["x-medusa"] == "" || headers["x-helios"] == "" || headers["x-khronos"] == "" {
			t.Fatalf("%s: missing core headers: %v", tc.name, headers)
		}
		khronos, err := strconv.ParseUint(headers["x-khronos"], 10, 32)
		if err != nil {
			t.Fatalf("%s: invalid x-khronos %q: %v", tc.name, headers["x-khronos"], err)
		}

		argusRaw, err := base64.StdEncoding.DecodeString(headers["x-argus"])
		if err != nil {
			t.Fatalf("%s: x-argus base64 decode failed: %v", tc.name, err)
		}
		if len(argusRaw) < 64 || argusRaw[0] != 0xf2 || argusRaw[1] != 0x81 {
			t.Fatalf("%s: x-argus is not a 551 envelope (len=%d prefix=%x)", tc.name, len(argusRaw), argusRaw[:min(2, len(argusRaw))])
		}

		ladonRaw, err := base64.StdEncoding.DecodeString(headers["x-ladon"])
		if err != nil {
			t.Fatalf("%s: x-ladon base64 decode failed: %v", tc.name, err)
		}
		if len(ladonRaw) < 20 || (len(ladonRaw)-4)%16 != 0 {
			t.Fatalf("%s: x-ladon is not a real ARX envelope (len=%d)", tc.name, len(ladonRaw))
		}
		ladonNonce := binary.LittleEndian.Uint32(ladonRaw[:4])
		if wantLadon := ladonHeader(uint32(khronos), ladonNonce, "8662"); headers["x-ladon"] != wantLadon {
			t.Fatalf("%s: x-ladon does not match x-khronos/aid", tc.name)
		}

		gorgonRaw, err := hex.DecodeString(headers["x-gorgon"])
		if err != nil || len(gorgonRaw) < 6 {
			t.Fatalf("%s: invalid x-gorgon %q (%v)", tc.name, headers["x-gorgon"], err)
		}
		if gorgonRaw[4] != tc.prof.Flags[0] || gorgonRaw[5] != tc.prof.Flags[1] {
			t.Fatalf("%s: x-gorgon bytes 4-5 = %02x%02x, want %02x%02x", tc.name, gorgonRaw[4], gorgonRaw[5], tc.prof.Flags[0], tc.prof.Flags[1])
		}
		gorgons = append(gorgons, headers["x-gorgon"])

		if gotFlags := extractMedusaV5SealFlags(t, headers["x-medusa"], uint32(khronos)); gotFlags != tc.prof.Flags {
			t.Fatalf("%s: x-medusa sealed flags = %x, want %x", tc.name, gotFlags, tc.prof.Flags)
		}

		sum := md5.Sum(body)
		if wantStub := strings.ToUpper(hex.EncodeToString(sum[:])); headers["x-ss-stub"] != wantStub {
			t.Fatalf("%s: x-ss-stub = %q, want %q", tc.name, headers["x-ss-stub"], wantStub)
		}
	}
	if gorgons[0] == gorgons[1] {
		t.Fatal("distinct profile flags produced identical x-gorgon")
	}
}

func TestArgusLadonGoldenVectors(t *testing.T) {
	const ladonNonce uint32 = 0x04030201
	if got, want := ladonHeader(1_800_000_000, ladonNonce, "8662"), "AQIDBPhgjvKhYEWp2lodHDSBnITF8APHUjBLe2ja98bNrRn+"; got != want {
		t.Fatalf("ladon golden mismatch: got %s, want %s", got, want)
	}
	query := "aid=8662&device_id=7000000000000000001&iid=7000000000000000002&version_name=7.1.3.32&_rticket=1800000000999&ts=1800000000"
	body := []byte(`{"video_id":"123","biz_param":{"video_platform":3}}`)
	wantArgus := "8oGzD48Lx0I+DCXDwk+l2r54SBRLSexXn2DlWQdGZE1UFZXj1GWup1ztpbF3eGeKcJAItaddhQwgYm7odM2byEYHtJ0pNvNUAoumWtQPqducerNIGe0Hs3z5V7oJDVgEySh6Kqc69jI8T+zU13SblzavSSZGSegC030jul66JPvjsBGzZoerKy88GDYDbumRNPCtqnfztLNNlGwmnA+0Tv+dnBC1xJ9rIEBThybfhq8wL5YqxxstLwuLGffOIlbxoQdheycfZBDpJG5kiK4eX7b3gr+PVkmCZBkJleZIYDl22UQS7nQGJKyu/a0U2MC7oWo="
	if got := argusHeader(query, md5Raw(body), 1_800_000_000, 4294967295, "8662", "7000000000000000001", "7000000000000000002"); got != wantArgus {
		t.Fatalf("argus golden mismatch:\n got %s\nwant %s", got, wantArgus)
	}
}
