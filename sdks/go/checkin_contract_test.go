package bugbarn

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// contract is sdks/check-in-contract.json, shared with the TypeScript and Python SDKs.
type contract struct {
	URLs []struct {
		Endpoint, Slug, URL string
	} `json:"urls"`
	Bodies []struct {
		Name     string
		Status   string
		Interval int
		Grace    int
		Schedule string
		Timezone string
		Message  string
		Wire     map[string]any
	} `json:"bodies"`
	Refused []struct {
		Name     string
		Status   string
		Interval int
		Schedule string
		Timezone string
	} `json:"refused"`
}

func loadContract(t *testing.T) contract {
	t.Helper()
	raw, err := os.ReadFile("../check-in-contract.json")
	if err != nil {
		t.Fatal(err)
	}
	var c contract
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

var durationPart = regexp.MustCompile(`(\d+(?:\.\d+)?)([hms])`)

// wireSeconds reads a duration text in any of the SDKs' spellings (3600s, 1h, 1h0m0s) as seconds.
func wireSeconds(t *testing.T, text string) float64 {
	t.Helper()
	parts := durationPart.FindAllStringSubmatch(text, -1)
	if len(parts) == 0 {
		t.Fatalf("not a duration: %q", text)
	}
	total := 0.0
	for _, p := range parts {
		n, _ := strconv.ParseFloat(p[1], 64)
		total += n * map[string]float64{"h": 3600, "m": 60, "s": 1}[p[2]]
	}
	return total
}

func TestCheckInURLsFollowTheSharedContract(t *testing.T) {
	for _, c := range loadContract(t).URLs {
		if got := checkInURL(c.Endpoint, c.Slug); got != c.URL {
			t.Errorf("%s + %q: got %s, want %s", c.Endpoint, c.Slug, got, c.URL)
		}
	}
}

func TestCheckInBodiesFollowTheSharedContract(t *testing.T) {
	seen := make(chan map[string]any, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		seen <- body
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	Init(Options{APIKey: "k", Endpoint: srv.URL})
	defer Shutdown(2 * time.Second)

	for _, c := range loadContract(t).Bodies {
		var opts []CheckInOption
		if c.Interval > 0 {
			opts = append(opts, CheckInInterval(time.Duration(c.Interval)*time.Second))
		}
		if c.Grace > 0 {
			opts = append(opts, CheckInGrace(time.Duration(c.Grace)*time.Second))
		}
		if c.Schedule != "" {
			opts = append(opts, CheckInSchedule(c.Schedule, c.Timezone))
		}
		if c.Message != "" {
			opts = append(opts, CheckInMessage(c.Message))
		}
		if !CheckIn("job", c.Status, opts...) || !Flush(2*time.Second) {
			t.Fatalf("%s: check-in was not sent", c.Name)
		}
		body := <-seen
		for _, key := range []string{"interval", "grace"} {
			if text, ok := body[key].(string); ok {
				body[key] = wireSeconds(t, text)
			}
		}
		for key, want := range c.Wire {
			if body[key] != want {
				t.Errorf("%s: %s = %v, want %v", c.Name, key, body[key], want)
			}
		}
		if len(body) != len(c.Wire) {
			t.Errorf("%s: body %v has keys beyond %v", c.Name, body, c.Wire)
		}
	}
}

func TestCheckInRefusesWhatTheSharedContractRefuses(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	Init(Options{APIKey: "k", Endpoint: srv.URL})
	defer Shutdown(2 * time.Second)

	for _, c := range loadContract(t).Refused {
		var opts []CheckInOption
		if c.Interval > 0 {
			opts = append(opts, CheckInInterval(time.Duration(c.Interval)*time.Second))
		}
		if c.Schedule != "" || c.Timezone != "" {
			opts = append(opts, CheckInSchedule(c.Schedule, c.Timezone))
		}
		if CheckIn("job", c.Status, opts...) {
			t.Errorf("%s: the check-in was accepted", c.Name)
		}
	}
	Flush(2 * time.Second)
	if n := requests.Load(); n != 0 {
		t.Errorf("%d requests reached the server, want none", n)
	}
}

// Flush polls for check-ins in flight while new ones start. It used to wait on a
// sync.WaitGroup whose count rose from zero meanwhile, which panics with "WaitGroup is
// reused before previous Wait has returned" in the host application.
func TestFlushWhileCheckInsStartDoesNotPanic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(time.Millisecond)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	Init(Options{APIKey: "k", Endpoint: srv.URL})
	defer Shutdown(2 * time.Second)

	for i := 0; i < 100; i++ {
		CheckIn("job", CheckInOK)
		Flush(5 * time.Millisecond)
	}
	if !Flush(2 * time.Second) {
		t.Error("check-ins still in flight after two seconds")
	}
}
