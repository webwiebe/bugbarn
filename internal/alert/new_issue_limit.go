package alert

import (
	"sync"
	"time"
)

const (
	// newIssueMailMax is how many new-issue mails one project may send per
	// window. A fingerprint gap that opens a new issue per event would
	// otherwise mail the admin once per event.
	newIssueMailMax = 5
	// newIssueMailWindow is the length of the counting window.
	newIssueMailWindow = 10 * time.Minute
)

// newIssueLimiter caps new-issue mails per project per window.
type newIssueLimiter struct {
	max    int
	window time.Duration
	now    func() time.Time

	mu       sync.Mutex
	projects map[string]*issueWindow
}

type issueWindow struct {
	start      time.Time
	sent       int
	suppressed int
}

func newNewIssueLimiter() *newIssueLimiter {
	return &newIssueLimiter{max: newIssueMailMax, window: newIssueMailWindow, now: time.Now, projects: map[string]*issueWindow{}}
}

// admit records a new issue for slug. send is true when the issue's own mail may
// go out; first is true for the first issue a window holds back.
func (l *newIssueLimiter) admit(slug string) (send, first bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	w := l.projects[slug]
	if w == nil || now.Sub(w.start) >= l.window {
		w = &issueWindow{start: now}
		l.projects[slug] = w
	}
	if w.sent < l.max {
		w.sent++
		return true, false
	}
	w.suppressed++
	return false, w.suppressed == 1
}
