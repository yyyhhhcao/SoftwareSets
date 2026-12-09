//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"douyin/internal/hg"
	"douyin/internal/media"
)

const defaultEpisode = "7681278708421757977"

type liveMP4 struct {
	url, label  string
	stream      hg.Stream
	prefix      []byte
	size        int64
	normalized  hevcInfo // HEVC metadata from the cencPlan output
	original    hevcInfo // HEVC metadata directly from the encrypted MP4, before cencPlan
	originalErr error
	client      *http.Client // direct loopback client
	close       func()
}

func openLive(w io.Writer, episode string, timeout time.Duration) (*liveMP4, error) {
	// A fresh in-memory guest profile keeps the diagnostic independent of the app.
	client, err := hg.New(hg.Config{})
	if err != nil {
		return nil, errors.New("cannot initialize Hongguo guest client")
	}
	loopback := &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: timeout, IdleConnTimeout: 30 * time.Second}}
	attempt := func(ctx context.Context, id, label string) (*liveMP4, error) {
		pb, err := client.ResolvePlayback(ctx, id)
		if err != nil {
			return nil, liveError("guest playback resolution", err)
		}
		key, err := hg.DecodeKeyHex(pb.KeyHex)
		if err != nil || len(key) != 16 {
			return nil, errors.New("guest playback returned no CENC key")
		}
		var last error = errors.New("guest playback returned no progressive CENC MP4")
		if strings.TrimSpace(pb.AudioURL) != "" {
			return nil, errors.New("guest playback returned split audio/video")
		}
		for _, stream := range hg.OrderedStreams(pb, "", false) {
			if stream.HLS || stream.Dash {
				continue
			}
			for _, source := range []string{stream.URL, stream.BackupURL} {
				if source == "" || ctx.Err() != nil {
					continue
				}
				mp4, err := openLiveStream(ctx, client.MediaClient(), loopback, timeout, source, stream, key)
				if err == nil {
					mp4.label = label
					return mp4, nil
				}
				last = err
			}
		}
		return nil, last
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	baseline, err := attempt(ctx, episode, "requested episode")
	cancel()
	if err == nil {
		return baseline, nil
	}
	fmt.Fprintf(w, "live requested episode unavailable (%v); trying guest Discover\n", err)
	// Discover's recommendation channel is available to anonymous clients.
	// Try the first episode that actually resolves and exposes a HEVC MP4.
	ctx, cancel = context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var cursor string
	last := errors.New("guest Discover returned no playable HEVC episode")
	for ctx.Err() == nil {
		page, err := client.Discover(ctx, "推荐", cursor)
		if err != nil {
			return nil, liveError("guest Discover", err)
		}
		for _, series := range page.Items {
			if ctx.Err() != nil {
				break
			}
			if series.IsUpcoming() {
				continue
			}
			episodes, err := client.ListEpisodes(ctx, series.ID)
			if err != nil {
				last = liveError("guest episode list", err)
				continue
			}
			for _, candidate := range episodes {
				if ctx.Err() != nil {
					break
				}
				if candidate.ID == "" || candidate.ID == episode {
					continue
				}
				mp4, err := attempt(ctx, candidate.ID, "guest Discover episode")
				if err == nil {
					return mp4, nil
				}
				last = err
			}
		}
		if !page.HasMore || page.Cursor == "" || page.Cursor == cursor {
			break
		}
		cursor = page.Cursor
	}
	if ctx.Err() != nil {
		return nil, liveError("guest Discover playback", ctx.Err())
	}
	return nil, last
}

func openLiveStream(ctx context.Context, cdn, loopback *http.Client, timeout time.Duration, source string, stream hg.Stream, key []byte) (*liveMP4, error) {
	url, closeRoute, err := media.ExposeProxy(ctx, source, media.StreamOptions{Client: cdn, DecryptKey: key}, true)
	if err != nil {
		return nil, liveError("CENC proxy creation", err)
	}
	prefix, size, err := fetchMP4Prefix(ctx, loopback, url)
	if err != nil {
		closeRoute()
		return nil, liveError("CENC MP4 ranged prefix", err)
	}
	patched, err := extractHEVCInfo(prefix)
	if err != nil {
		closeRoute()
		return nil, liveError("CENC MP4 HEVC metadata", err)
	}
	// Read the original hvcC from the CDN; preserve the original VPS/SPS bytes.
	// A separate budget lets the playback matrix run even if this extra read fails.
	rawCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var original hevcInfo
	rawPrefix, _, originalErr := fetchMP4Prefix(rawCtx, cdn, source)
	if originalErr == nil {
		original, originalErr = extractHEVCInfo(rawPrefix)
	}
	if originalErr != nil {
		originalErr = liveError("original HEVC metadata", originalErr)
	}
	return &liveMP4{url: url, stream: stream, prefix: prefix, size: size, normalized: patched,
		original: original, originalErr: originalErr, client: loopback, close: func() {
			closeRoute()
			loopback.CloseIdleConnections()
		}}, nil
}

func liveError(stage string, err error) error {
	// SDK/upstream errors can contain signed URLs, keys or a response body.
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s timed out", stage)
	}
	return fmt.Errorf("%s failed (%T)", stage, err)
}
