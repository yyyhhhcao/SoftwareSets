// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

// Live integration test against the real fanqie app API. Skipped under -short
// and without FQ_LIVE_TEST=1, since it registers an anonymous device on the
// server and reads a real chapter.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveAppChannel(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	if os.Getenv("FQ_LIVE_TEST") == "" {
		t.Skip("set FQ_LIVE_TEST=1 to run the live fanqie api test")
	}
	dir := t.TempDir()
	cfg := DefaultConfig(dir)
	cfg.DisableOHG = true
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// 十日终焉第 6 章（与 JS 固件同章；内容会变，只验结构）。
	const bookID = "7143038691944959011"
	dirRes, err := svc.Directory(ctx, BuiltinSourceID, bookID, false)
	if err != nil {
		t.Fatalf("Directory: %v", err)
	}
	if len(dirRes.Chapters) < 10 {
		t.Fatalf("chapters = %d", len(dirRes.Chapters))
	}
	webDir, werr := svc.web.Directory(ctx, bookID)
	if werr == nil {
		var webLocked, appLocked int
		for _, c := range webDir.Chapters {
			if c.Locked {
				webLocked++
			}
		}
		for _, c := range dirRes.Chapters {
			if c.Locked {
				appLocked++
			}
		}
		t.Logf("directory source=%s chapters=%d: web locked=%d app locked=%d", dirRes.SourceName, len(dirRes.Chapters), webLocked, appLocked)
		if dirRes.SourceName != SourceApp {
			t.Fatalf("directory SourceName = %q, want %q", dirRes.SourceName, SourceApp)
		}
		if appLocked > 0 {
			t.Fatalf("free web novel must have no locked chapters via app directory, got %d", appLocked)
		}
	}
	itemID := dirRes.Chapters[5].ItemID

	ch, err := svc.Chapter(ctx, BuiltinSourceID, bookID, itemID, true)
	if err != nil {
		t.Fatalf("Chapter: %v", err)
	}
	t.Logf("source=%s locked=%v paras=%d title=%q prev=%q next=%q",
		ch.SourceName, ch.Locked, len(ch.Paragraphs), ch.Title, ch.PrevItemID, ch.NextItemID)
	if ch.SourceName != SourceApp {
		t.Fatalf("SourceName = %q, want %q (app channel should serve free chapters)", ch.SourceName, SourceApp)
	}
	if ch.Locked {
		t.Fatal("free chapter must not be locked via app channel")
	}
	if len(ch.Paragraphs) < 5 {
		t.Fatalf("paragraphs = %d", len(ch.Paragraphs))
	}
	total := 0
	for _, p := range ch.Paragraphs {
		total += len(p)
		if strings.Contains(p, "<") && strings.Contains(p, ">") {
			t.Fatalf("paragraph contains markup: %.60q", p)
		}
	}
	if total < 500 {
		t.Fatalf("total text len = %d", total)
	}

	// 设备档案应已落盘。
	if _, err := os.Stat(filepath.Join(dir, "fanqie-app-device.json")); err != nil {
		t.Fatalf("device profile not persisted: %v", err)
	}

	// 连续三章稳定性。
	for i := 6; i < 9; i++ {
		c2, err := svc.Chapter(ctx, BuiltinSourceID, bookID, dirRes.Chapters[i].ItemID, true)
		if err != nil {
			t.Fatalf("chapter %d: %v", i, err)
		}
		if len(c2.Paragraphs) == 0 {
			t.Fatalf("chapter %d empty", i)
		}
	}
}
