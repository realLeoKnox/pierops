package server

import "time"

// One fixed polling timer per existing upload loop; interval changes never
// create another goroutine/timer or emit a burst of missed reports.
type monitoringSchedule struct {
	last    time.Time
	started bool
}

func (s *monitoringSchedule) due(now time.Time, period time.Duration, immediate bool) bool {
	if !s.started {
		s.started = true
		s.last = now
		if immediate {
			return true
		}
		return false
	}
	if now.Sub(s.last) < period {
		return false
	}
	s.last = now
	return true
}
