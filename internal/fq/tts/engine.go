// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package tts

import (
	"context"
	"errors"
	"sync"
)

// State is the observable snapshot emitted by Engine on each transition.
type State struct {
	Active         bool
	Playing        bool
	Paused         bool
	Loading        bool
	SourceID       string
	BookID         string
	ItemID         string
	ParaIdx        int
	TotalParas     int
	Speed          float64
	Volume         float64
	ChapterDone    bool
	ErrMsg         string
	UsingFallback  bool
	FallbackNotice bool // true once when automatic fallback to system TTS triggers
}

// EngineOptions configures an Engine instance.
type EngineOptions struct {
	Primary        Provider
	Fallback       Provider
	FallbackSystem bool
	Voice          string
	FallbackVoice  string
	Format         string // preferred format ("wav" or "mp3")
	Cache          *Cache
	NewPlayer      PlayerFactory
	Speed          float64
	Volume         float64
	OnState        func(State)
}

type prefetchSlot struct {
	chapterGen uint64
	paraIdx    int
	cancel     context.CancelFunc
	done       chan struct{}
	clip       AudioClip
	err        error
}

// Engine manages paragraph-by-paragraph TTS synthesis, next-paragraph
// background prefetch, optional fallback to offline system TTS, and audio
// playback via an injectable PlayerFactory.
type Engine struct {
	mu                sync.Mutex
	opts              EngineOptions
	chapter           ChapterInput
	chapterGen        uint64
	stepGen           uint64
	emitSeq           uint64
	active            bool
	playing           bool
	paused            bool
	loading           bool
	paraIdx           int
	errMsg            string
	usingFallback     bool
	fallbackAnnounced bool
	speed             float64
	volume            float64

	synthCancel context.CancelFunc
	prefetch    *prefetchSlot
	player      AudioPlayer
	onEndOff    func()

	wg sync.WaitGroup

	playerMu    sync.Mutex // serializes Play/Pause/Close calls against player races
	emitMu      sync.Mutex
	lastEmitted uint64
}

// NewEngine creates an idle TTS playback engine.
func NewEngine(opts EngineOptions) *Engine {
	if opts.NewPlayer == nil {
		opts.NewPlayer = DefaultPlayerFactory
	}
	opts.Format = NormalizeFormat(opts.Format)
	speed := ClampSpeed(opts.Speed)
	vol := 1.0
	if opts.Volume > 0 {
		vol = ClampVolume(opts.Volume)
	}
	return &Engine{
		opts:   opts,
		speed:  speed,
		volume: vol,
	}
}

// Reconfigure updates provider, voice, fallback, and cache settings for
// subsequent synthesis calls without interrupting unrelated callers.
func (e *Engine) Reconfigure(opts EngineOptions) {
	e.mu.Lock()
	if opts.NewPlayer == nil {
		if e.opts.NewPlayer != nil {
			opts.NewPlayer = e.opts.NewPlayer
		} else {
			opts.NewPlayer = DefaultPlayerFactory
		}
	}
	if opts.OnState == nil {
		opts.OnState = e.opts.OnState
	}
	opts.Format = NormalizeFormat(opts.Format)
	e.opts = opts
	e.fallbackAnnounced = false
	e.usingFallback = false
	if opts.Speed > 0 {
		e.speed = ClampSpeed(opts.Speed)
		if e.player != nil {
			e.player.SetSpeed(e.speed)
			e.player.SetPreservesPitch(true)
		}
	}
	e.cancelPrefetchLocked()
	e.mu.Unlock()
}

// State returns a snapshot of the engine's current playback state.
func (e *Engine) State() State {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snapshotLocked(false, false)
}

// Start begins reading chapter from startPara (skipping empty paragraphs).
func (e *Engine) Start(chapter ChapterInput, startPara int) {
	chapter.Paragraphs = append([]string(nil), chapter.Paragraphs...)

	e.mu.Lock()
	oldPlayer, oldOff := e.stopPlaybackLocked()
	e.cancelPrefetchLocked()
	e.chapterGen++
	e.chapter = chapter
	e.errMsg = ""
	e.usingFallback = false
	e.fallbackAnnounced = false

	if len(chapter.Paragraphs) == 0 {
		e.active, e.playing, e.paused, e.loading = false, false, false, false
		e.paraIdx = 0
		e.errMsg = ErrEmptyText.Error()
		seq, st, cb := e.nextEmitLocked(false, false)
		e.mu.Unlock()
		closePlayer(oldPlayer, oldOff)
		e.deliver(seq, st, cb)
		return
	}
	if startPara < 0 {
		startPara = 0
	}
	if startPara >= len(chapter.Paragraphs) {
		startPara = len(chapter.Paragraphs) - 1
	}
	idx := findNextSpeakable(chapter.Paragraphs, startPara)
	if idx < 0 {
		idx = findPrevSpeakable(chapter.Paragraphs, startPara)
	}
	if idx < 0 {
		e.active, e.playing, e.paused, e.loading = false, false, false, false
		e.paraIdx = 0
		e.errMsg = ErrEmptyText.Error()
		seq, st, cb := e.nextEmitLocked(false, false)
		e.mu.Unlock()
		closePlayer(oldPlayer, oldOff)
		e.deliver(seq, st, cb)
		return
	}
	e.active = true
	e.paused = false
	e.playing = false
	seq, st, cb := e.launchParagraphLocked(idx)
	e.mu.Unlock()

	closePlayer(oldPlayer, oldOff)
	e.deliver(seq, st, cb)
}

// Pause pauses active playback (or holds a loading paragraph paused once ready).
func (e *Engine) Pause() {
	e.mu.Lock()
	if !e.active || e.paused {
		e.mu.Unlock()
		return
	}
	e.paused = true
	e.playing = false
	p := e.player
	seq, st, cb := e.nextEmitLocked(false, false)
	e.mu.Unlock()

	if p != nil {
		e.playerMu.Lock()
		p.Pause()
		e.playerMu.Unlock()
	}
	e.deliver(seq, st, cb)
}

// Resume resumes paused playback.
func (e *Engine) Resume() {
	e.mu.Lock()
	if !e.active || !e.paused {
		e.mu.Unlock()
		return
	}
	e.paused = false
	p := e.player
	if p != nil {
		e.playing = true
		seq, st, cb := e.nextEmitLocked(false, false)
		e.mu.Unlock()
		e.playerMu.Lock()
		e.mu.Lock()
		stillPlaying := e.player == p && e.playing && !e.paused && e.active
		e.mu.Unlock()
		if stillPlaying {
			p.Play()
		}
		e.playerMu.Unlock()
		e.deliver(seq, st, cb)
		return
	}
	// If synthesis failed while paused, retry current paragraph.
	if !e.loading && e.errMsg != "" {
		e.errMsg = ""
		seq, st, cb := e.launchParagraphLocked(e.paraIdx)
		e.mu.Unlock()
		e.deliver(seq, st, cb)
		return
	}
	seq, st, cb := e.nextEmitLocked(false, false)
	e.mu.Unlock()
	e.deliver(seq, st, cb)
}

// Toggle pauses when active and playing/loading, or resumes when paused.
func (e *Engine) Toggle() {
	e.mu.Lock()
	active, paused := e.active, e.paused
	e.mu.Unlock()
	if !active {
		return
	}
	if paused {
		e.Resume()
	} else {
		e.Pause()
	}
}

// Stop halts playback, cancels all in-flight synthesis/prefetch requests, and
// closes the active audio player.
func (e *Engine) Stop() {
	e.mu.Lock()
	wasActive := e.active || e.playing || e.paused || e.loading || e.errMsg != "" || e.player != nil
	oldPlayer, oldOff := e.stopPlaybackLocked()
	e.cancelPrefetchLocked()
	e.chapterGen++
	e.active = false
	e.playing = false
	e.paused = false
	e.loading = false
	e.errMsg = ""
	e.usingFallback = false
	e.fallbackAnnounced = false
	var seq uint64
	var st State
	var cb func(State)
	if wasActive {
		seq, st, cb = e.nextEmitLocked(false, false)
	}
	e.mu.Unlock()

	closePlayer(oldPlayer, oldOff)
	if wasActive {
		e.deliver(seq, st, cb)
	}
}

// StepParagraph moves forward (delta > 0) or backward (delta < 0) by speakable
// paragraphs inside the active chapter.
func (e *Engine) StepParagraph(delta int) {
	if delta == 0 {
		return
	}
	e.mu.Lock()
	if !e.active || len(e.chapter.Paragraphs) == 0 {
		e.mu.Unlock()
		return
	}
	target := e.paraIdx
	steps := delta
	if steps > 0 {
		for steps > 0 {
			next := findNextSpeakable(e.chapter.Paragraphs, target+1)
			if next < 0 {
				break
			}
			target = next
			steps--
		}
	} else {
		for steps < 0 {
			prev := findPrevSpeakable(e.chapter.Paragraphs, target-1)
			if prev < 0 {
				break
			}
			target = prev
			steps++
		}
	}
	if target == e.paraIdx && e.errMsg == "" {
		e.mu.Unlock()
		return
	}
	oldPlayer, oldOff := e.stopPlaybackLocked()
	e.errMsg = ""
	e.playing = false
	seq, st, cb := e.launchParagraphLocked(target)
	e.mu.Unlock()

	closePlayer(oldPlayer, oldOff)
	e.deliver(seq, st, cb)
}

// SetSpeed updates playback speed (clamped to 0.5..2.0) and preserves pitch on
// the active player immediately.
func (e *Engine) SetSpeed(speed float64) float64 {
	s := ClampSpeed(speed)
	e.mu.Lock()
	changed := e.speed != s
	e.speed = s
	p := e.player
	active := e.active
	var seq uint64
	var st State
	var cb func(State)
	if changed && active {
		seq, st, cb = e.nextEmitLocked(false, false)
	}
	e.mu.Unlock()

	if p != nil {
		p.SetSpeed(s)
		p.SetPreservesPitch(true)
	}
	if changed && active {
		e.deliver(seq, st, cb)
	}
	return s
}

// SetVolume updates playback gain (clamped to 0..1) on the active player.
func (e *Engine) SetVolume(vol float64) float64 {
	v := ClampVolume(vol)
	e.mu.Lock()
	e.volume = v
	p := e.player
	e.mu.Unlock()
	if p != nil {
		p.SetVolume(v)
	}
	return v
}

// Wait blocks until all background synthesis and prefetch goroutines finish.
// Intended for graceful shutdown and deterministic leak checks in tests.
func (e *Engine) Wait() {
	e.wg.Wait()
}

func (e *Engine) stopPlaybackLocked() (AudioPlayer, func()) {
	e.stepGen++
	if e.synthCancel != nil {
		e.synthCancel()
		e.synthCancel = nil
	}
	p := e.player
	off := e.onEndOff
	e.player = nil
	e.onEndOff = nil
	return p, off
}

func (e *Engine) cancelPrefetchLocked() {
	if e.prefetch != nil {
		e.prefetch.cancel()
		e.prefetch = nil
	}
}

func (e *Engine) snapshotLocked(chapterDone, fallbackNotice bool) State {
	return State{
		Active:         e.active,
		Playing:        e.playing,
		Paused:         e.paused,
		Loading:        e.loading,
		SourceID:       e.chapter.SourceID,
		BookID:         e.chapter.BookID,
		ItemID:         e.chapter.ItemID,
		ParaIdx:        e.paraIdx,
		TotalParas:     len(e.chapter.Paragraphs),
		Speed:          e.speed,
		Volume:         e.volume,
		ChapterDone:    chapterDone,
		ErrMsg:         e.errMsg,
		UsingFallback:  e.usingFallback,
		FallbackNotice: fallbackNotice,
	}
}

func (e *Engine) nextEmitLocked(chapterDone, fallbackNotice bool) (uint64, State, func(State)) {
	e.emitSeq++
	return e.emitSeq, e.snapshotLocked(chapterDone, fallbackNotice), e.opts.OnState
}

func (e *Engine) deliver(seq uint64, st State, cb func(State)) {
	if cb == nil {
		return
	}
	e.emitMu.Lock()
	if seq <= e.lastEmitted {
		e.emitMu.Unlock()
		return
	}
	e.lastEmitted = seq
	cb(st)
	e.emitMu.Unlock()
}

func (e *Engine) launchParagraphLocked(paraIdx int) (uint64, State, func(State)) {
	e.stepGen++
	stepGen := e.stepGen
	chGen := e.chapterGen
	e.paraIdx = paraIdx
	e.loading = true
	e.playing = false
	e.errMsg = ""

	ctx, cancel := context.WithCancel(context.Background())
	e.synthCancel = cancel

	// Take ownership of matching in-flight prefetch, otherwise discard stale slot.
	var pf *prefetchSlot
	if e.prefetch != nil && e.prefetch.chapterGen == chGen && e.prefetch.paraIdx == paraIdx {
		pf = e.prefetch
		e.prefetch = nil
	} else {
		e.cancelPrefetchLocked()
	}

	opts := e.opts
	ch := e.chapter
	text := ch.Paragraphs[paraIdx]

	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer cancel()

		var clip AudioClip
		var err error
		if pf != nil {
			select {
			case <-pf.done:
				clip, err = pf.clip, pf.err
			case <-ctx.Done():
				pf.cancel()
				return
			}
			// If prefetch was canceled externally, retry under this step's ctx.
			if errors.Is(err, context.Canceled) && ctx.Err() == nil {
				clip, err = synthesizeClip(ctx, opts, ch, text)
			}
		} else {
			clip, err = synthesizeClip(ctx, opts, ch, text)
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			e.finishSynthError(stepGen, err)
			return
		}
		e.finishSynthSuccess(chGen, stepGen, paraIdx, clip, opts.NewPlayer)
	}()

	return e.nextEmitLocked(false, false)
}

func (e *Engine) finishSynthError(stepGen uint64, err error) {
	e.mu.Lock()
	if e.stepGen != stepGen || !e.active {
		e.mu.Unlock()
		return
	}
	e.loading = false
	e.playing = false
	e.paused = true
	e.errMsg = err.Error()
	seq, st, cb := e.nextEmitLocked(false, false)
	e.mu.Unlock()
	e.deliver(seq, st, cb)
}

func (e *Engine) finishSynthSuccess(chGen, stepGen uint64, paraIdx int, clip AudioClip, factory PlayerFactory) {
	p, err := factory(clip)
	if err != nil {
		e.finishSynthError(stepGen, err)
		return
	}

	e.mu.Lock()
	if e.stepGen != stepGen || !e.active {
		e.mu.Unlock()
		p.Close()
		return
	}
	speed := e.speed
	vol := e.volume
	paused := e.paused
	e.player = p
	e.loading = false
	e.playing = !paused
	e.errMsg = ""

	fallbackNotice := false
	if clip.UsedFallback {
		e.usingFallback = true
		if !e.fallbackAnnounced {
			e.fallbackAnnounced = true
			fallbackNotice = true
		}
	}

	off := p.OnEnd(func() {
		e.handleTrackEnd(chGen, stepGen, paraIdx)
	})
	e.onEndOff = off

	// Prefetch next speakable paragraph while this one plays.
	if nextIdx := findNextSpeakable(e.chapter.Paragraphs, paraIdx+1); nextIdx >= 0 {
		e.startPrefetchLocked(chGen, nextIdx)
	}

	seq, st, cb := e.nextEmitLocked(false, fallbackNotice)
	e.mu.Unlock()

	p.SetVolume(vol)
	p.SetSpeed(speed)
	p.SetPreservesPitch(true)
	if !paused {
		e.playerMu.Lock()
		e.mu.Lock()
		stillPlay := e.player == p && e.stepGen == stepGen && e.active && !e.paused
		e.mu.Unlock()
		if stillPlay {
			p.Play()
		}
		e.playerMu.Unlock()
	}
	e.deliver(seq, st, cb)
}

func (e *Engine) startPrefetchLocked(chGen uint64, paraIdx int) {
	if e.prefetch != nil && e.prefetch.chapterGen == chGen && e.prefetch.paraIdx == paraIdx {
		return
	}
	e.cancelPrefetchLocked()
	ctx, cancel := context.WithCancel(context.Background())
	slot := &prefetchSlot{
		chapterGen: chGen,
		paraIdx:    paraIdx,
		cancel:     cancel,
		done:       make(chan struct{}),
	}
	e.prefetch = slot
	opts := e.opts
	ch := e.chapter
	text := ch.Paragraphs[paraIdx]

	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer close(slot.done)
		defer cancel()
		slot.clip, slot.err = synthesizeClip(ctx, opts, ch, text)
	}()
}

func (e *Engine) handleTrackEnd(chGen, stepGen uint64, finishedIdx int) {
	e.mu.Lock()
	if e.chapterGen != chGen || e.stepGen != stepGen || !e.active {
		e.mu.Unlock()
		return
	}
	oldPlayer, oldOff := e.stopPlaybackLocked()
	nextIdx := findNextSpeakable(e.chapter.Paragraphs, finishedIdx+1)
	if nextIdx < 0 {
		e.cancelPrefetchLocked()
		e.active = false
		e.playing = false
		e.paused = false
		e.loading = false
		seq, st, cb := e.nextEmitLocked(true, false)
		e.mu.Unlock()
		closePlayer(oldPlayer, oldOff)
		e.deliver(seq, st, cb)
		return
	}
	e.paused = false
	seq, st, cb := e.launchParagraphLocked(nextIdx)
	e.mu.Unlock()

	closePlayer(oldPlayer, oldOff)
	e.deliver(seq, st, cb)
}

func synthesizeClip(ctx context.Context, opts EngineOptions, ch ChapterInput, text string) (AudioClip, error) {
	norm := NormalizeText(text)
	if norm == "" {
		return AudioClip{}, ErrEmptyText
	}
	if opts.Primary == nil {
		return AudioClip{}, ErrUnavailable
	}
	bookKey := ch.BookKey()
	itemID := ch.ItemID
	primaryID := opts.Primary.ID()
	primaryFmt := NormalizeFormat(opts.Format)
	if primaryID == ProviderSystem {
		primaryFmt = FormatWAV
	}

	if opts.Cache != nil {
		if data, ok := opts.Cache.Get(bookKey, itemID, primaryID, opts.Voice, primaryFmt, norm); ok {
			return AudioClip{Data: data, Format: primaryFmt}, nil
		}
	}

	clip, err := opts.Primary.Synthesize(ctx, norm, opts.Voice)
	if err == nil {
		clip.Format = NormalizeFormat(clip.Format)
		if opts.Cache != nil && len(clip.Data) > 0 {
			_ = opts.Cache.Put(bookKey, itemID, primaryID, opts.Voice, clip.Format, norm, clip.Data)
		}
		return clip, nil
	}
	if ctx.Err() != nil {
		return AudioClip{}, ctx.Err()
	}

	// Automatic fallback to offline system provider when custom provider fails.
	if opts.FallbackSystem && opts.Fallback != nil && primaryID != opts.Fallback.ID() {
		fbID := opts.Fallback.ID()
		if opts.Cache != nil {
			if data, ok := opts.Cache.Get(bookKey, itemID, fbID, opts.FallbackVoice, FormatWAV, norm); ok {
				return AudioClip{Data: data, Format: FormatWAV, UsedFallback: true}, nil
			}
		}
		fbClip, fbErr := opts.Fallback.Synthesize(ctx, norm, opts.FallbackVoice)
		if fbErr == nil {
			fbClip.Format = NormalizeFormat(fbClip.Format)
			fbClip.UsedFallback = true
			if opts.Cache != nil && len(fbClip.Data) > 0 {
				_ = opts.Cache.Put(bookKey, itemID, fbID, opts.FallbackVoice, fbClip.Format, norm, fbClip.Data)
			}
			return fbClip, nil
		}
		if ctx.Err() != nil {
			return AudioClip{}, ctx.Err()
		}
	}
	return AudioClip{}, err
}

func closePlayer(p AudioPlayer, off func()) {
	if off != nil {
		off()
	}
	if p != nil {
		p.Close()
	}
}

func findNextSpeakable(paras []string, start int) int {
	if start < 0 {
		start = 0
	}
	for i := start; i < len(paras); i++ {
		if NormalizeText(paras[i]) != "" {
			return i
		}
	}
	return -1
}

func findPrevSpeakable(paras []string, start int) int {
	if start >= len(paras) {
		start = len(paras) - 1
	}
	for i := start; i >= 0; i-- {
		if NormalizeText(paras[i]) != "" {
			return i
		}
	}
	return -1
}
