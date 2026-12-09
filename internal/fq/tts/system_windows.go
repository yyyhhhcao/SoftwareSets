// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package tts

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
)

const createNoWindow = 0x08000000

// SystemProvider synthesizes speech offline using Windows
// System.Speech.Synthesis.SpeechSynthesizer invoked via hidden PowerShell.
type SystemProvider struct {
	psBin string
}

// NewSystemProvider returns the Windows offline system TTS provider.
func NewSystemProvider() *SystemProvider {
	return &SystemProvider{}
}

func (p *SystemProvider) powerShellPath() string {
	if p != nil && p.psBin != "" {
		return p.psBin
	}
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	return filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
}

func (p *SystemProvider) ID() string { return ProviderSystem }

func (p *SystemProvider) ListVoices(ctx context.Context) ([]Voice, error) {
	const script = `
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
Add-Type -AssemblyName System.Speech
$s = New-Object System.Speech.Synthesis.SpeechSynthesizer
try {
  foreach ($v in $s.GetInstalledVoices()) {
    if ($v.Enabled) {
      $i = $v.VoiceInfo
      Write-Output ($i.Name + "` + "`t" + `" + $i.Culture.Name)
    }
  }
} finally {
  $s.Dispose()
}
`
	out, err := p.runPowerShell(ctx, script)
	if err != nil {
		return nil, fmt.Errorf("tts: list Windows voices: %w", err)
	}
	lines := strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
	seen := make(map[string]bool, len(lines))
	voices := make([]Voice, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, lang, _ := strings.Cut(line, "\t")
		name = strings.TrimSpace(name)
		lang = strings.TrimSpace(lang)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		voices = append(voices, Voice{ID: name, Name: name, Lang: lang})
	}
	SortVoices(voices)
	return voices, nil
}

func (p *SystemProvider) Synthesize(ctx context.Context, text string, voice string) (AudioClip, error) {
	norm := NormalizeText(text)
	if norm == "" {
		return AudioClip{}, ErrEmptyText
	}

	inFile, err := os.CreateTemp("", "mydouyin-tts-*.txt")
	if err != nil {
		return AudioClip{}, fmt.Errorf("tts: create temp text: %w", err)
	}
	inPath := inFile.Name()
	if _, err := inFile.WriteString(norm); err != nil {
		_ = inFile.Close()
		_ = os.Remove(inPath)
		return AudioClip{}, err
	}
	if err := inFile.Close(); err != nil {
		_ = os.Remove(inPath)
		return AudioClip{}, err
	}
	defer func() { _ = os.Remove(inPath) }()

	outFile, err := os.CreateTemp("", "mydouyin-tts-*.wav")
	if err != nil {
		return AudioClip{}, fmt.Errorf("tts: create temp wav: %w", err)
	}
	outPath := outFile.Name()
	if err := outFile.Close(); err != nil {
		_ = os.Remove(outPath)
		return AudioClip{}, err
	}
	defer func() { _ = os.Remove(outPath) }()

	voice = strings.TrimSpace(voice)
	script := fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
Add-Type -AssemblyName System.Speech
$inPath = %s
$outPath = %s
$wantVoice = %s
$s = New-Object System.Speech.Synthesis.SpeechSynthesizer
try {
  if ($wantVoice -ne '') {
    $matched = $false
    foreach ($v in $s.GetInstalledVoices()) {
      if ($v.Enabled -and $v.VoiceInfo.Name -eq $wantVoice) {
        $matched = $true
        break
      }
    }
    if (-not $matched) {
      [Console]::Error.WriteLine('MYDOUYIN_VOICE_NOT_FOUND')
      exit 3
    }
    $s.SelectVoice($wantVoice)
  }
  $text = [System.IO.File]::ReadAllText($inPath, [System.Text.Encoding]::UTF8)
  $s.SetOutputToWaveFile($outPath)
  $s.Speak($text)
} finally {
  $s.SetOutputToNull()
  $s.Dispose()
}
`, psUTF8(inPath), psUTF8(outPath), psUTF8(voice))

	if _, err := p.runPowerShell(ctx, script); err != nil {
		if ctx.Err() != nil {
			return AudioClip{}, ctx.Err()
		}
		if strings.Contains(err.Error(), "MYDOUYIN_VOICE_NOT_FOUND") {
			return AudioClip{}, fmt.Errorf("%w: %s", ErrVoiceNotFound, voice)
		}
		return AudioClip{}, fmt.Errorf("tts: Windows SpeechSynthesizer failed: %w", err)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		return AudioClip{}, fmt.Errorf("tts: read synthesized wav: %w", err)
	}
	if len(data) == 0 {
		return AudioClip{}, fmt.Errorf("tts: Windows SpeechSynthesizer produced empty audio")
	}
	return AudioClip{Data: data, Format: FormatWAV}, nil
}

func (p *SystemProvider) runPowerShell(ctx context.Context, script string) (string, error) {
	cmd := exec.CommandContext(ctx, p.powerShellPath(),
		"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden",
		"-ExecutionPolicy", "Bypass",
		"-EncodedCommand", encodePowerShell(script),
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return "", fmt.Errorf("%s", detail)
		}
		return "", err
	}
	return stdout.String(), nil
}

// psUTF8 decodes s from UTF-8 base64 inside PowerShell to prevent any literal
// quoting or injection issues across Unicode paths and voice names.
func psUTF8(s string) string {
	return "[System.Text.Encoding]::UTF8.GetString([System.Convert]::FromBase64String('" +
		base64.StdEncoding.EncodeToString([]byte(s)) + "'))"
}

func encodePowerShell(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, len(u)*2)
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[i*2:], c)
	}
	return base64.StdEncoding.EncodeToString(b)
}
