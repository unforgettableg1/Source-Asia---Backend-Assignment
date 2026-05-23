package main

import (
	"sync"
	"time"
)

type userRateStats struct {
	AcceptedInCurrentWindow int `json:"accepted_in_current_window"`
	RejectedCumulative      int `json:"rejected_cumulative"`
}

type rateLimitTotals struct {
	AcceptedInCurrentWindow int `json:"accepted_in_current_window"`
	RejectedCumulative      int `json:"rejected_cumulative"`
	Users                   int `json:"users"`
}

type userRateData struct {
	acceptedTimestamps []time.Time
	rejectedCumulative int
}

type rateLimiterStore struct {
	mu     sync.Mutex
	users  map[string]*userRateData
	limit  int
	window time.Duration
}

func newRateLimiterStore(limit int, window time.Duration) *rateLimiterStore {
	return &rateLimiterStore{
		users:  make(map[string]*userRateData),
		limit:  limit,
		window: window,
	}
}

func (s *rateLimiterStore) accept(userID string) (accepted bool, acceptedCount int, rejectedCount int) {
	now := time.Now()

	s.mu.Lock()
	defer s.mu.Unlock()

	data, ok := s.users[userID]
	if !ok {
		data = &userRateData{}
		s.users[userID] = data
	}

	data.acceptedTimestamps = pruneOld(data.acceptedTimestamps, now, s.window)
	if len(data.acceptedTimestamps) >= s.limit {
		data.rejectedCumulative++
		return false, len(data.acceptedTimestamps), data.rejectedCumulative
	}

	data.acceptedTimestamps = append(data.acceptedTimestamps, now)
	return true, len(data.acceptedTimestamps), data.rejectedCumulative
}

func (s *rateLimiterStore) stats() (map[string]userRateStats, rateLimitTotals) {
	now := time.Now()

	s.mu.Lock()
	defer s.mu.Unlock()

	users := make(map[string]userRateStats, len(s.users))
	totals := rateLimitTotals{Users: len(s.users)}

	for userID, data := range s.users {
		data.acceptedTimestamps = pruneOld(data.acceptedTimestamps, now, s.window)
		accepted := len(data.acceptedTimestamps)

		users[userID] = userRateStats{
			AcceptedInCurrentWindow: accepted,
			RejectedCumulative:      data.rejectedCumulative,
		}

		totals.AcceptedInCurrentWindow += accepted
		totals.RejectedCumulative += data.rejectedCumulative
	}

	return users, totals
}

func pruneOld(timestamps []time.Time, now time.Time, window time.Duration) []time.Time {
	cutoff := now.Add(-window)
	idx := 0
	for idx < len(timestamps) && timestamps[idx].Before(cutoff) {
		idx++
	}
	if idx == 0 {
		return timestamps
	}
	return append([]time.Time(nil), timestamps[idx:]...)
}
