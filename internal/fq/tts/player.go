// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package tts

import (
	"bytes"

	"github.com/egoist/mygo/audio"
	// Apache-2.0 pure-Go MP3 decoder (github.com/hajimehoshi/go-mp3 v0.3.4).
	// Do NOT import github.com/egoist/mygo/audio/aac (LGPL-2.1+ go-aac).
	_ "github.com/egoist/mygo/audio/mp3"
)

// AudioPlayer abstracts *audio.Player so the engine can be tested offline.
type AudioPlayer interface {
	Play()
	Pause()
	Stop()
	Close()
	SetVolume(v float64)
	SetSpeed(s float64)
	SetPreservesPitch(on bool)
	OnEnd(fn func()) (off func())
}

// PlayerFactory opens a paused AudioPlayer for a synthesized clip.
type PlayerFactory func(clip AudioClip) (AudioPlayer, error)

type mygoPlayer struct {
	p *audio.Player
}

func (m mygoPlayer) Play()                      { m.p.Play() }
func (m mygoPlayer) Pause()                     { m.p.Pause() }
func (m mygoPlayer) Stop()                      { m.p.Stop() }
func (m mygoPlayer) Close()                     { m.p.Close() }
func (m mygoPlayer) SetVolume(v float64)        { m.p.SetVolume(v) }
func (m mygoPlayer) SetSpeed(s float64)         { m.p.SetSpeed(s) }
func (m mygoPlayer) SetPreservesPitch(on bool)  { m.p.SetPreservesPitch(on) }
func (m mygoPlayer) OnEnd(fn func()) (o func()) { return m.p.OnEnd(fn) }

// DefaultPlayerFactory decodes WAV (built-in MIT) and MP3 (Apache-2.0 go-mp3)
// streams using mygo/audio.
func DefaultPlayerFactory(clip AudioClip) (AudioPlayer, error) {
	p, err := audio.OpenStream(bytes.NewReader(clip.Data))
	if err != nil {
		return nil, err
	}
	return mygoPlayer{p: p}, nil
}
