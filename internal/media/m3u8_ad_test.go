package media

import (
	"strings"
	"testing"
)

func TestFilterM3U8Ads(t *testing.T) {
	t.Parallel()
	playlist := strings.Join([]string{
		"#EXTM3U",
		"#EXT-X-VERSION:3",
		"#EXT-X-TARGETDURATION:10",
		"#EXTINF:10.0,",
		"main1.ts",
		"#EXTINF:10.0,",
		"main2.ts",
		"#EXTINF:10.0,",
		"main3.ts",
		"#EXTINF:10.0,",
		"main4.ts",
		"#EXTINF:10.0,",
		"main5.ts",
		"#EXTINF:10.0,",
		"main6.ts",
		"#EXT-X-DISCONTINUITY",
		"#EXTINF:5.0,",
		"ad1.ts",
		"#EXTINF:5.0,",
		"ad2.ts",
		"#EXT-X-DISCONTINUITY",
		"#EXTINF:10.0,",
		"main7.ts",
		"#EXTINF:10.0,",
		"main8.ts",
		"#EXTINF:10.0,",
		"main9.ts",
		"#EXTINF:10.0,",
		"main10.ts",
		"#EXT-X-ENDLIST",
	}, "\n")

	cleaned, dropped := filterM3U8Ads(playlist)
	if dropped != 2 {
		t.Fatalf("dropped = %d, want 2", dropped)
	}
	if strings.Contains(cleaned, "ad1.ts") || strings.Contains(cleaned, "ad2.ts") {
		t.Fatalf("ad segments remained:\n%s", cleaned)
	}
	if !strings.Contains(cleaned, "main1.ts") || !strings.Contains(cleaned, "main10.ts") {
		t.Fatalf("main segments lost:\n%s", cleaned)
	}

	// CUE-OUT / CUE-IN span removal.
	cuePlaylist := strings.Join([]string{
		"#EXTM3U",
		"#EXTINF:10.0,",
		"a.ts",
		"#EXT-X-CUE-OUT:10",
		"#EXTINF:5.0,",
		"cue_ad.ts",
		"#EXT-X-CUE-IN",
		"#EXTINF:10.0,",
		"b.ts",
		"#EXT-X-ENDLIST",
	}, "\n")
	cleaned, dropped = filterM3U8Ads(cuePlaylist)
	if dropped != 1 || strings.Contains(cleaned, "cue_ad.ts") || !strings.Contains(cleaned, "a.ts") || !strings.Contains(cleaned, "b.ts") {
		t.Fatalf("cue filter failed: dropped=%d\n%s", dropped, cleaned)
	}

	// Pre-roll discontinuity ad at segment 0 must not leave an orphaned #EXTINF in head.
	preroll := strings.Join([]string{
		"#EXTM3U",
		"#EXT-X-VERSION:3",
		"#EXT-X-TARGETDURATION:10",
		"#EXTINF:5.0,",
		"preroll_ad.ts",
		"#EXT-X-DISCONTINUITY",
		"#EXTINF:10.0,",
		"m1.ts",
		"#EXTINF:10.0,",
		"m2.ts",
		"#EXTINF:10.0,",
		"m3.ts",
		"#EXT-X-ENDLIST",
	}, "\n")
	cleaned, dropped = filterM3U8Ads(preroll)
	if dropped != 1 || strings.Contains(cleaned, "preroll_ad.ts") || strings.Contains(cleaned, "#EXTINF:5.0") || strings.Count(cleaned, "#EXTINF:") != 3 {
		t.Fatalf("preroll filter failed: dropped=%d\n%s", dropped, cleaned)
	}

	// Master playlist must remain untouched.
	master := "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1000\nchild.m3u8\n"
	if out, n := filterM3U8Ads(master); n != 0 || out != master {
		t.Fatalf("master modified: n=%d out=%q", n, out)
	}
}
