package gophers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type webRetryTransport func(*http.Request) (*http.Response, error)

func (transport webRetryTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

// webRetryBody records when Run closes a response so the next attempt can check it.
type webRetryBody struct {
	io.Reader
	closed bool
}

func (body *webRetryBody) Close() error {
	body.closed = true
	return nil
}

func webRetryRequestFactory(ctx context.Context) RequestFactory {
	return func() *http.Request {
		return AssertResultError(http.NewRequestWithContext(ctx, http.MethodGet, "https://example.org", nil))
	}
}

// Check retry delays and response body handling after HTTP 429 responses.
func TestWebRetryRateLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var start = time.Now()
		// Each 429 advances the synctest clock by the longer of Retry-After and backoff.
		var retryAfterValues = []string{
			"30", // Wait 30s instead of the initial 2s.
			start.Add(40 * time.Second).UTC().Format(http.TimeFormat), // Only 10s remain until this date.
			"invalid", // Fall back to the third delay of 8s.
		}
		var attempts int
		var previous *webRetryBody
		var client = &http.Client{Transport: webRetryTransport(func(request *http.Request) (*http.Response, error) {
			if previous != nil && !previous.closed {
				t.Fatal("previous response body is still open")
			}
			previous = &webRetryBody{Reader: strings.NewReader("result")}
			var response = &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: previous}
			if attempts < len(retryAfterValues) {
				response.StatusCode = http.StatusTooManyRequests
				response.Header.Set("Retry-After", retryAfterValues[attempts])
			}
			attempts++
			return response, nil
		})}
		var response, err = (WebRetry{}).Run(client, webRetryRequestFactory(t.Context()))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		// The caller owns the final body, so it must still be open.
		if response.StatusCode != http.StatusOK || attempts != 4 || previous.closed {
			t.Fatalf("status = %d, attempts = %d, closed = %v", response.StatusCode, attempts, previous.closed)
		}
		var elapsed = time.Since(start)
		if elapsed != 48*time.Second {
			t.Fatalf("elapsed = %v, want 30s + 10s + 8s", elapsed)
		}
	})
}

// Verify that Run returns the last response immediately at the attempt limit.
func TestWebRetryFinalResponse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var start = time.Now()
		var attempts int
		var client = &http.Client{Transport: webRetryTransport(func(request *http.Request) (*http.Response, error) {
			attempts++
			if attempts == 1 {
				return nil, context.DeadlineExceeded
			}
			return &http.Response{StatusCode: http.StatusTooManyRequests, Body: io.NopCloser(strings.NewReader("limited"))}, nil
		})}
		// Wait 1s after the transport error and 2s after the first 429.
		// At the attempt limit, Run must return the last 429 immediately with its body.
		var retry = WebRetry{AttemptLimit: 3, Delay: time.Second}
		var response, err = retry.Run(client, webRetryRequestFactory(t.Context()))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var body, readError = io.ReadAll(response.Body)
		if response.StatusCode != http.StatusTooManyRequests || readError != nil || string(body) != "limited" {
			t.Fatalf("unexpected final response: %d %q %v", response.StatusCode, body, readError)
		}
		if attempts != 3 || time.Since(start) != 3*time.Second {
			t.Fatalf("attempts = %d, elapsed = %v", attempts, time.Since(start))
		}
	})
}

// Verify that a context deadline interrupts backoff before the next attempt.
func TestWebRetryCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// The deadline interrupts the default 2s backoff before a second request can start.
		var ctx, cancel = context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		var attempts int
		var client = &http.Client{Transport: webRetryTransport(func(request *http.Request) (*http.Response, error) {
			attempts++
			return &http.Response{StatusCode: http.StatusTooManyRequests, Body: http.NoBody}, nil
		})}
		var _, err = (WebRetry{}).Run(client, webRetryRequestFactory(ctx))
		if !errors.Is(err, context.DeadlineExceeded) || attempts != 1 {
			t.Fatalf("err = %v, attempts = %d", err, attempts)
		}
	})
}
