package analytics

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
)

// Errors of ParsePageView; their text is the body of the 400 answer.
var (
	ErrInvalidPageViewJSON = errors.New("invalid JSON")
	ErrNoPathname          = errors.New("pathname is required")
)

// pageViewPayload is the body of a page view collect call.
type pageViewPayload struct {
	Pathname         string            `json:"pathname"`
	Hostname         string            `json:"hostname"`
	Referrer         string            `json:"referrer"`
	VisitorID        string            `json:"visitorId"`
	SessionID        string            `json:"sessionId"`
	ScreenWidth      int               `json:"screenWidth"`
	Duration         int64             `json:"duration"`
	MaxScrollPct     int               `json:"maxScrollPct"`
	InteractionCount int               `json:"interactionCount"`
	ExitPathname     string            `json:"exitPathname"`
	Props            map[string]string `json:"props"`
	Environment      string            `json:"environment"`
}

// ParsePageView reads the body of a collect call into a page view received at
// at. The caller sets ProjectID.
func ParsePageView(body []byte, at time.Time) (PageView, error) {
	var p pageViewPayload
	if err := json.Unmarshal(body, &p); err != nil {
		return PageView{}, ErrInvalidPageViewJSON
	}
	if strings.TrimSpace(p.Pathname) == "" {
		return PageView{}, ErrNoPathname
	}
	referrerHost, referrerPath := splitReferrer(p.Referrer)
	props := capPageViewProps(p.Props)
	setPageViewEnvironment(props, p.Environment)
	return PageView{
		Ts:               at.UTC(),
		Pathname:         p.Pathname,
		Hostname:         p.Hostname,
		ReferrerHost:     referrerHost,
		ReferrerPath:     referrerPath,
		VisitorID:        p.VisitorID,
		SessionID:        p.SessionID,
		DurationMs:       p.Duration,
		ScreenWidth:      p.ScreenWidth,
		MaxScrollPct:     p.MaxScrollPct,
		InteractionCount: p.InteractionCount,
		ExitPathname:     p.ExitPathname,
		Props:            props,
	}, nil
}

// ValidEnvironment accepts 1 to 64 letters, digits, dots, underscores and hyphens.
func ValidEnvironment(v string) bool {
	if v == "" || len(v) > 64 {
		return false
	}
	for _, c := range v {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// splitReferrer returns the host and path of a referrer URL, or empty strings
// when it is blank or does not parse.
func splitReferrer(referrer string) (host, path string) {
	if referrer == "" {
		return "", ""
	}
	u, err := url.Parse(referrer)
	if err != nil {
		return "", ""
	}
	return u.Host, u.Path
}

// capPageViewProps keeps at most 10 props and cuts each value to 200 bytes.
func capPageViewProps(in map[string]string) map[string]string {
	props := make(map[string]string, len(in))
	count := 0
	for k, v := range in {
		if count >= 10 {
			break
		}
		if len(v) > 200 {
			v = v[:200]
		}
		props[k] = v
		count++
	}
	return props
}

// setPageViewEnvironment puts the environment in props, where the environment
// filter reads it, so the page-view table needs no new column. It runs after the
// props cap so the environment can never be the prop that is cut. An invalid
// value is dropped.
func setPageViewEnvironment(props map[string]string, field string) {
	if env := strings.TrimSpace(field); ValidEnvironment(env) {
		props["environment"] = env
	} else if !ValidEnvironment(props["environment"]) {
		delete(props, "environment")
	}
}
