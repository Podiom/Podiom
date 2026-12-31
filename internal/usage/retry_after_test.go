package usage

import (
	"net/http"
	"testing"
	"time"
)

func TestRetryAfterFallsBackForExpiredValues(t *testing.T) {
	const fallback = 5 * time.Minute
	for _, header := range []string{
		"-120",
		"0",
		time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat),
		"9223372036854775807",
	} {
		t.Run(header, func(t *testing.T) {
			start := time.Now()
			deadline := retryAfter(header, fallback)
			if deadline.Before(start.Add(fallback)) || deadline.After(time.Now().Add(fallback)) {
				t.Errorf("retryAfter(%q) = %v, want a %s fallback", header, deadline, fallback)
			}
		})
	}
}

func TestRetryAfterHonorsFutureValues(t *testing.T) {
	const fallback = 5 * time.Minute
	start := time.Now()
	deadline := retryAfter("60", fallback)
	if deadline.Before(start.Add(time.Minute)) || deadline.After(time.Now().Add(time.Minute)) {
		t.Errorf("retryAfter(60) = %v, want a one-minute delay", deadline)
	}

	future := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	if got := retryAfter(future.Format(http.TimeFormat), fallback); !got.Equal(future) {
		t.Errorf("retryAfter(%v) = %v, want the header date", future, got)
	}
}
