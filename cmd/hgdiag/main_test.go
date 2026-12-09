package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"douyin/internal/hg"
)

func TestDumpDefaultConfig(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"--dump-default-config"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	var got hg.PlaybackConfig
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal stdout: %v\nraw=%s", err, stdout.String())
	}
	want := hg.DefaultPlaybackConfig()
	if !got.Equal(want) || got.Revision != want.Revision || got.SchemaVersion != want.SchemaVersion {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestSignAndVerifyConfigCLI(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	privB64 := base64.StdEncoding.EncodeToString(priv)

	dir := t.TempDir()
	keyFile := filepath.Join(dir, "ephemeral.key")
	if err := os.WriteFile(keyFile, []byte(privB64+"\n"), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}

	statusZero := int64(0)
	inCfg := hg.DefaultPlaybackConfig()
	inCfg.Revision = 7
	inCfg.UpdatedAt = "2026-12-02T08:00:00Z"
	inCfg.FlagsHex = "0400"
	inCfg.Status = &statusZero

	inBytes, err := json.MarshalIndent(inCfg, "", "  ")
	if err != nil {
		t.Fatalf("marshal input config: %v", err)
	}
	inFile := filepath.Join(dir, "in.json")
	if err := os.WriteFile(inFile, inBytes, 0o644); err != nil {
		t.Fatalf("write input config: %v", err)
	}
	signedFile := filepath.Join(dir, "signed.json")

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"--sign-config", inFile,
		"--key", keyFile,
		"--pub-key", pubB64,
		"--out", signedFile,
	}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("sign file failed: exit=%d stderr=%s", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected empty stdout when --out is set, got: %q", stdout.String())
	}
	if strings.Contains(stderr.String(), privB64) {
		t.Fatalf("stderr leaked private key material")
	}

	signedBytes, err := os.ReadFile(signedFile)
	if err != nil {
		t.Fatalf("read signed file: %v", err)
	}
	verified, err := hg.VerifyPlaybackConfig(signedBytes, pub)
	if err != nil {
		t.Fatalf("VerifyPlaybackConfig: %v", err)
	}
	if verified.Revision != 7 || verified.FlagsHex != "0400" || verified.StatusValue() != 0 {
		t.Fatalf("unexpected verified config: %+v", verified)
	}

	t.Setenv("MYGO_UPDATER_PRIVATE_KEY", privB64)
	stdout.Reset()
	stderr.Reset()
	code = run([]string{
		"--sign-config", "-",
		"--pub-key", pubB64,
	}, bytes.NewReader(inBytes), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("sign stdin failed: exit=%d stderr=%s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), privB64) || strings.Contains(stderr.String(), privB64) {
		t.Fatalf("output leaked private key material")
	}
	if _, err := hg.VerifyPlaybackConfig(stdout.Bytes(), pub); err != nil {
		t.Fatalf("VerifyPlaybackConfig(stdin output): %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{
		"--sign-config", inFile,
		"--key", keyFile,
	}, strings.NewReader(""), &stdout, &stderr)
	if code == 0 {
		t.Fatalf("expected mismatch error against default public key, got exit 0")
	}
	if strings.Contains(stdout.String(), privB64) || strings.Contains(stderr.String(), privB64) {
		t.Fatalf("mismatch error leaked private key material")
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{
		"--sign-config", "-",
		"--key", keyFile,
		"--pub-key", pubB64,
	}, strings.NewReader(`{"schema_version":1,"routes":["v5_player"],"flag_hex":"0000"}`), &stdout, &stderr)
	if code == 0 {
		t.Fatalf("expected error on unknown JSON field flag_hex, got exit 0")
	}

	var (
		serveStatus = http.StatusOK
		serveBody   = signedBytes
		gotCacheHdr string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCacheHdr = r.Header.Get("Cache-Control")
		w.WriteHeader(serveStatus)
		_, _ = w.Write(serveBody)
	}))
	defer srv.Close()

	stdout.Reset()
	stderr.Reset()
	code = run([]string{
		"--verify-r2",
		"--config-url", srv.URL,
		"--pub-key", pubB64,
	}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("verify-r2 OK failed: exit=%d stderr=%s", code, stderr.String())
	}
	if gotCacheHdr != "no-cache" {
		t.Fatalf("Cache-Control header = %q, want no-cache", gotCacheHdr)
	}
	var verifiedOut hg.PlaybackConfig
	if err := json.Unmarshal(stdout.Bytes(), &verifiedOut); err != nil {
		t.Fatalf("unmarshal verify-r2 stdout: %v", err)
	}
	if verifiedOut.Revision != 7 || verifiedOut.FlagsHex != "0400" || verifiedOut.StatusValue() != 0 {
		t.Fatalf("verify-r2 output mismatch: %+v", verifiedOut)
	}

	var env hg.SignedPlaybackConfig
	if err := json.Unmarshal(signedBytes, &env); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	rawSig, _ := base64.StdEncoding.DecodeString(env.Signature)
	rawSig[0] ^= 0xff
	env.Signature = base64.StdEncoding.EncodeToString(rawSig)
	serveBody, _ = json.Marshal(env)

	stdout.Reset()
	stderr.Reset()
	code = run([]string{
		"--verify-r2",
		"--config-url", srv.URL,
		"--pub-key", pubB64,
	}, strings.NewReader(""), &stdout, &stderr)
	if code == 0 {
		t.Fatalf("verify-r2 accepted tampered signature")
	}

	serveStatus = http.StatusNotFound
	serveBody = nil
	stdout.Reset()
	stderr.Reset()
	code = run([]string{
		"--verify-r2",
		"--config-url", srv.URL,
		"--pub-key", pubB64,
	}, strings.NewReader(""), &stdout, &stderr)
	if code == 0 {
		t.Fatalf("verify-r2 accepted HTTP 404")
	}
}

func TestPrepareTempProfileDoesNotMutateSource(t *testing.T) {
	srcDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "hongguo-device.json")
	orig := []byte(`{"device_id_str":"123456","install_id_str":"654321"}`)
	if err := os.WriteFile(srcFile, orig, 0o600); err != nil {
		t.Fatalf("write source profile: %v", err)
	}

	tmpDir, copyFile, err := prepareTempProfile(srcFile)
	if err != nil {
		t.Fatalf("prepareTempProfile: %v", err)
	}
	if copyFile == srcFile {
		t.Fatalf("temp copy path equals source path")
	}
	if err := os.WriteFile(copyFile, []byte(`{"mutated":true}`), 0o600); err != nil {
		t.Fatalf("mutate temp copy: %v", err)
	}
	if err := os.RemoveAll(tmpDir); err != nil {
		t.Fatalf("cleanup temp dir: %v", err)
	}

	got, err := os.ReadFile(srcFile)
	if err != nil {
		t.Fatalf("read source profile: %v", err)
	}
	if !bytes.Equal(got, orig) {
		t.Fatalf("source profile was mutated: got %q, want %q", got, orig)
	}
}
