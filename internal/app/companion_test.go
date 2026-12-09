package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"douyin/internal/companion"
	"douyin/internal/tvbox"
)

// Turning on 客厅伴侣服务 serves a TV that pairs by the code shown: it gets
// this machine's sign-ins, and the setting is saved.
func TestCompanionServiceServesAPairedTV(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	root, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	sess := filepath.Join(root, "Douyin", "bilibili-session.json")
	if err := os.MkdirAll(filepath.Dir(sess), 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(sess, []byte(`{"SESSDATA":"desk"}`), 0o600)

	a := &app{settingsFile: filepath.Join(root, "Douyin", "settings.json")}
	a.setCompanion(true, false)
	defer a.setCompanion(false, false)
	if a.comp.srv == nil || !a.current().Companion {
		t.Fatalf("service not on: %q", a.comp.err)
	}
	code, _ := a.comp.srv.NewCode()
	tv := companion.NewClient(filepath.Join(t.TempDir(), "pair.json"), "tv-1", "客厅电视")
	ctx := context.Background()
	if _, err := tv.Pair(ctx, "127.0.0.1", a.comp.srv.Port(), code); err != nil {
		t.Fatal(err)
	}
	exp, err := tv.Export(ctx, companion.PartSessions)
	if err != nil {
		t.Fatal(err)
	}
	if len(exp.Files) != 1 || exp.Files[0].Path != "Douyin/bilibili-session.json" || string(exp.Files[0].Data) != `{"SESSDATA":"desk"}` {
		t.Fatalf("export = %+v", exp.Files)
	}
	a.setCompanion(false, false)
	if a.comp.srv != nil || a.current().Companion {
		t.Fatal("service still on")
	}
}

func TestTVSendToLivingRoomEpisode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                                string
		count, epIdx, wantNumber, wantIndex int
	}{
		{"movie", 1, 0, 1, 0},
		{"series first", 3, 0, 1, 0},
		{"series last", 3, 2, 3, 2},
		{"unknown episode", 1, -1, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tp := &tvPlayer{
				site:   tvbox.Site{Key: "cms"},
				vod:    tvbox.Vod{ID: "42"},
				detail: tvbox.VodDetail{Routes: []tvbox.PlayRoute{{Episodes: make([]tvbox.Episode, tc.count)}}},
				epIdx:  tc.epIdx,
				resume: 42 * time.Second,
			}
			var a app
			var h companion.Handoff
			a.tvSendToLivingRoom(tp, func(sent companion.Handoff) int {
				h = sent
				return 1
			})
			if h.Item.Episode != tc.wantNumber || h.Episode != tc.wantIndex || h.Item.Progress != 42*time.Second || h.PositionSec != 42 {
				t.Fatalf("handoff = %+v, want item episode %d and playback index %d at 42s", h, tc.wantNumber, tc.wantIndex)
			}
		})
	}
}
