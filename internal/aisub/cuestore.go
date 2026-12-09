package aisub

import (
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// CueStore holds transcribed cues ordered by Start for lock-light UI reads
// and concurrent background appends or translation backfills.
type CueStore struct {
	mu      sync.RWMutex
	cues    []Cue
	aheadTo time.Duration
}

// NewCueStore returns an empty CueStore.
func NewCueStore() *CueStore {
	return &CueStore{}
}

// Append adds new cues, ignores empty or inverted ranges, skips exact duplicates,
// and keeps the store sorted by Start. Returns the number of cues inserted.
func (s *CueStore) Append(in ...Cue) int {
	if len(in) == 0 {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	added := 0
	for _, c := range in {
		c.Text = strings.TrimSpace(c.Text)
		c.Translated = strings.TrimSpace(c.Translated)
		if c.Text == "" && c.Translated == "" {
			continue
		}
		if c.End <= c.Start {
			c.End = c.Start + 2*time.Second
		}
		if s.hasNearDuplicateLocked(c) {
			continue
		}
		s.cues = append(s.cues, c)
		if c.End > s.aheadTo {
			s.aheadTo = c.End
		}
		added++
	}
	if added > 0 {
		sort.SliceStable(s.cues, func(i, j int) bool {
			if s.cues[i].Start != s.cues[j].Start {
				return s.cues[i].Start < s.cues[j].Start
			}
			return s.cues[i].End < s.cues[j].End
		})
	}
	return added
}

func (s *CueStore) hasNearDuplicateLocked(c Cue) bool {
	for i := len(s.cues) - 1; i >= 0; i-- {
		cur := s.cues[i]
		diff := cur.Start - c.Start
		if diff < 0 {
			diff = -diff
		}
		if diff <= 350*time.Millisecond && cur.Text == c.Text {
			if cur.Translated == "" && c.Translated != "" {
				s.cues[i].Translated = c.Translated
			}
			return true
		}
	}
	return false
}

// SetTranslation fills Translated for the cue matching start and original text.
func (s *CueStore) SetTranslation(start time.Duration, text, translated string) bool {
	translated = strings.TrimSpace(translated)
	text = strings.TrimSpace(text)
	if translated == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.cues {
		if s.cues[i].Start == start && s.cues[i].Text == text {
			s.cues[i].Translated = translated
			return true
		}
	}
	return false
}

// SetAhead advances the furthest transcribed timestamp watermark.
func (s *CueStore) SetAhead(at time.Duration) {
	s.mu.Lock()
	if at > s.aheadTo {
		s.aheadTo = at
	}
	s.mu.Unlock()
}

// Active returns the cue active at media position at. When multiple cues overlap,
// their texts are joined in chronological order.
func (s *CueStore) Active(at time.Duration) (Cue, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := len(s.cues)
	if n == 0 {
		return Cue{}, false
	}
	// First cue whose Start > at; any active cue must lie before idx.
	idx := sort.Search(n, func(i int) bool { return s.cues[i].Start > at })
	if idx == 0 {
		return Cue{}, false
	}
	var matched []Cue
	for i := idx - 1; i >= 0; i-- {
		c := s.cues[i]
		if at >= c.Start && at < c.End {
			matched = append(matched, c)
		} else if at-c.Start > 30*time.Second {
			break
		}
	}
	if len(matched) == 0 {
		return Cue{}, false
	}
	if len(matched) == 1 {
		return matched[0], true
	}
	slices.Reverse(matched)
	var orig, trans []string
	out := Cue{Start: matched[0].Start, End: matched[0].End}
	for _, c := range matched {
		if c.End > out.End {
			out.End = c.End
		}
		if c.Text != "" {
			orig = append(orig, c.Text)
		}
		if c.Translated != "" {
			trans = append(trans, c.Translated)
		}
	}
	out.Text = strings.Join(orig, "\n")
	out.Translated = strings.Join(trans, "\n")
	return out, true
}

// Cues returns a copy of all cues in chronological order.
func (s *CueStore) Cues() []Cue {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.cues)
}

func (s *CueStore) preceding(at time.Duration) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	end := sort.Search(len(s.cues), func(i int) bool { return s.cues[i].Start >= at })
	var lines []string
	for _, cue := range s.cues[max(0, end-2):end] {
		if at-cue.End <= 15*time.Second {
			lines = append(lines, cue.Text)
		}
	}
	return lines
}

// Stats returns the current cue count and furthest transcribed timestamp.
func (s *CueStore) Stats() (count int, ahead time.Duration) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.cues), s.aheadTo
}

// Reset clears all stored cues and progress.
func (s *CueStore) Reset() {
	s.mu.Lock()
	s.cues = nil
	s.aheadTo = 0
	s.mu.Unlock()
}
