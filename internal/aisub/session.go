package aisub

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync"
	"time"

	"douyin/internal/media"
)

const (
	lookAhead = 20 * time.Second
	vodChunk  = 11 * time.Second
	liveChunk = 4500 * time.Millisecond
	pcmFrame  = time.Second / media.SubtitleSampleRate
)

type timeRange struct{ start, end time.Duration }

type translationJob struct {
	cues      []Cue
	preceding []string
	detected  string
}

type subtitleSession struct {
	ctx      context.Context
	cancel   context.CancelFunc
	onUpdate func()
	store    *CueStore
	live     bool
	wake     chan struct{}

	mu        sync.Mutex
	status    Status
	at        time.Duration
	ready     bool
	paused    bool
	window    timeRange
	stopWork  context.CancelFunc
	liveCueAt time.Duration
	liveReady time.Time
}

func newSession(parent context.Context, cfg Config, src StreamSource, open func(context.Context, StreamSource) (subtitleAudio, error), onUpdate func()) *subtitleSession {
	ctx, cancel := context.WithCancel(parent)
	s := &subtitleSession{
		ctx: ctx, cancel: cancel, onUpdate: onUpdate, store: NewCueStore(), live: src.Live,
		status: Status{Kind: StatusPreparing}, wake: make(chan struct{}, 1),
	}
	go s.run(cfg, src, open)
	return s
}

func (s *subtitleSession) UpdatePlayhead(at time.Duration, paused bool) {
	at = max(0, at.Truncate(pcmFrame))
	s.mu.Lock()
	wake := !s.ready || !s.live && (at != s.at || paused != s.paused)
	s.ready, s.at, s.paused = true, at, paused
	if !s.live && s.stopWork != nil && (at < s.window.start-time.Second || at >= s.window.end) {
		s.stopWork()
	}
	s.mu.Unlock()
	if wake {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

func (s *subtitleSession) Snapshot(at time.Duration) (Status, Cue, bool) {
	s.mu.Lock()
	st, liveAt, liveReady := s.status, s.liveCueAt, s.liveReady
	st.CueCount, st.AheadTo = s.store.Stats()
	s.mu.Unlock()
	cue, ok := s.store.Active(at)
	if !ok && s.live && !liveReady.IsZero() {
		// When recognition finishes after playback passed the line, show it on
		// a slightly delayed clock while preserving the original cue timestamps.
		cue, ok = s.store.Active(min(at, liveAt+time.Since(liveReady)))
	}
	return st, cue, ok
}

func (s *subtitleSession) Cues() []Cue { return s.store.Cues() }
func (s *subtitleSession) Close()      { s.cancel() }

func (s *subtitleSession) notify() {
	if s.onUpdate != nil && s.ctx.Err() == nil {
		s.onUpdate()
	}
}

func (s *subtitleSession) fail(err error) {
	s.mu.Lock()
	s.status.Kind, s.status.Detail = StatusError, err.Error()
	s.mu.Unlock()
	s.notify()
}

func (s *subtitleSession) run(cfg Config, src StreamSource, open func(context.Context, StreamSource) (subtitleAudio, error)) {
	s.notify()
	select {
	case <-s.ctx.Done():
		return
	case <-s.wake:
	}
	audio, err := open(s.ctx, src)
	if err != nil {
		s.fail(err)
		return
	}
	defer audio.Close()
	client := configuredClient(src.Client)
	var jobs chan translationJob
	if cfg.TranslateMode != TranslateOff {
		jobs = make(chan translationJob, 8)
		defer close(jobs)
		t := translator{cfg: cfg, http: client}
		if cfg.TranslateMode == TranslateFree {
			t.free = freeTranslation
		}
		go s.translate(t, jobs)
	}

	var coverage []timeRange
	var liveAt, endOfAudio time.Duration
	var audioEnded bool
	s.mu.Lock()
	liveAt = s.at
	s.mu.Unlock()
	for s.ctx.Err() == nil {
		s.mu.Lock()
		at := s.at
		start, end := uncovered(coverage, at, at+lookAhead+2*time.Second)
		if src.Duration > 0 {
			end = min(end, src.Duration.Truncate(pcmFrame))
		}
		if audioEnded {
			end = min(end, endOfAudio)
		}
		if src.Live {
			start, end = liveAt, liveAt+liveChunk
		}
		if start >= end || !src.Live && start >= at+15*time.Second {
			s.mu.Unlock()
			select {
			case <-s.ctx.Done():
				return
			case <-s.wake:
				continue
			}
		}
		ctx, cancel := context.WithCancel(s.ctx)
		s.window, s.stopWork = timeRange{at, at + lookAhead + 2*time.Second}, cancel
		s.mu.Unlock()

		length := min(end-start, vodChunk)
		readCtx, stopRead := context.WithTimeout(ctx, 35*time.Second)
		chunk, readErr := audio.Read(readCtx, start, length)
		if errors.Is(readErr, context.DeadlineExceeded) {
			readErr = errors.New("读取音频超时，请检查播放网络或切换音轨")
		}
		stopRead()
		var reply transcription
		var asrErr error
		if (readErr == nil || errors.Is(readErr, io.EOF)) && hasSpeechEnergy(chunk.Samples) {
			if !src.Live && readErr == nil {
				cutAtPause(&chunk)
			}
			reply, asrErr = transcribe(ctx, client, cfg, chunk.Samples)
		}
		s.mu.Lock()
		obsolete := ctx.Err() != nil
		s.stopWork = nil
		cancel()
		if obsolete {
			s.mu.Unlock()
			continue
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) || asrErr != nil {
			s.mu.Unlock()
			s.fail(errors.Join(readErr, asrErr))
			return
		}
		if src.Live && len(chunk.Samples) == 0 {
			s.mu.Unlock()
			s.fail(errors.New("直播音频已中断，请重新打开 AI 字幕"))
			return
		}
		if !src.Live && errors.Is(readErr, io.EOF) {
			// EOF after a seek past the media only bounds audio length from above.
			endOfAudio, audioEnded = max(start, chunk.End), true
		}
		processed := max(start, chunk.End)
		if processed == start && readErr == nil {
			s.mu.Unlock()
			s.fail(errors.New("音频解码器未返回可用的媒体时间"))
			return
		}
		coverage = addCoverage(coverage, timeRange{start, processed})
		liveAt = processed
		cues := reply.cues(chunk)
		var preceding []string
		if cfg.TranslateMode == TranslateLLM && len(cues) > 0 {
			preceding = s.store.preceding(cues[0].Start)
		}
		added := s.store.Append(cues...)
		s.store.SetAhead(processed)
		changed := s.status.Kind != StatusRunning
		s.status.Kind = StatusRunning
		if reply.Language != "" && s.status.DetectedLang != reply.Language {
			s.status.DetectedLang = reply.Language
			changed = true
		}
		if s.live && added > 0 {
			s.liveCueAt, s.liveReady = cues[0].Start, time.Now()
		}
		detected := s.status.DetectedLang
		s.mu.Unlock()
		if changed || added > 0 || processed > start {
			s.notify()
		}
		if jobs != nil && added > 0 {
			select {
			case jobs <- translationJob{cues, preceding, detected}:
			case <-s.ctx.Done():
				return
			}
		}
	}
}

func (s *subtitleSession) translate(t translator, jobs <-chan translationJob) {
	for job := range jobs {
		if s.ctx.Err() != nil {
			return
		}
		values, err := t.translate(s.ctx, job.cues, job.preceding, job.detected)
		if s.ctx.Err() != nil {
			return
		}
		var changed bool
		for i, value := range values {
			cue := job.cues[i]
			changed = s.store.SetTranslation(cue.Start, cue.Text, value) || changed
		}
		s.mu.Lock()
		if s.status.Kind == StatusRunning {
			detail := ""
			if err != nil {
				detail = "字幕翻译暂不可用，请检查翻译服务设置"
			}
			changed = changed || s.status.Detail != detail
			s.status.Detail = detail
		}
		s.mu.Unlock()
		if changed {
			s.notify()
		}
	}
}

func uncovered(ranges []timeRange, start, end time.Duration) (time.Duration, time.Duration) {
	for _, r := range ranges {
		if r.start > start {
			return start, min(end, r.start)
		}
		start = max(start, r.end)
		if start >= end {
			break
		}
	}
	return start, end
}

func addCoverage(ranges []timeRange, next timeRange) []timeRange {
	if next.end <= next.start {
		return ranges
	}
	first := 0
	for first < len(ranges) && ranges[first].end < next.start {
		first++
	}
	last := first
	for last < len(ranges) && ranges[last].start <= next.end {
		next.start = min(next.start, ranges[last].start)
		next.end = max(next.end, ranges[last].end)
		last++
	}
	return slices.Replace(ranges, first, last, next)
}

func cutAtPause(chunk *media.SubtitlePCM) {
	const frame = media.SubtitleSampleRate / 10
	for end := (len(chunk.Samples) - frame) / frame * frame; end >= 8*media.SubtitleSampleRate; end -= frame {
		if rms(chunk.Samples[end-frame:end+frame]) < 0.006 {
			chunk.Samples = chunk.Samples[:end]
			chunk.End = chunk.Start + time.Duration(end)*time.Second/media.SubtitleSampleRate
			return
		}
	}
}
