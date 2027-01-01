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

type webRetryBody struct {
	io.Reader
	closed bool
}

func (body *webRetryBody) Close() error {
	body.closed = true
	return nil
}

func TestWebRetryRateLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var start = time.Now()
		var retryDates = []string{"30", start.Add(40 * time.Second).UTC().Format(http.TimeFormat), "invalid"}
		var attempts int
		var previous *webRetryBody
		var client = &http.Client{Transport: webRetryTransport(func(request *http.Request) (*http.Response, error) {
			if previous != nil && !previous.closed {
				t.Fatal("previous response body is still open")
			}
			previous = &webRetryBody{Reader: strings.NewReader("result")}
			var response = &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: previous}
			if attempts < len(retryDates) {
				response.StatusCode = http.StatusTooManyRequests
				response.Header.Set("Retry-After", retryDates[attempts])
			}
			attempts++
			return response, nil
		})}
		var response, err = (WebRetry{}).Run(client, func() *http.Request {
			return AssertResultError(http.NewRequest(http.MethodGet, "https://example.org", nil))
		})
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK || attempts != 4 || previous.closed {
			t.Fatalf("status = %d, attempts = %d, closed = %v", response.StatusCode, attempts, previous.closed)
		}
		var elapsed = time.Since(start)
		if elapsed != 48*time.Second {
			t.Fatalf("elapsed = %v, want 30s + 10s + 8s", elapsed)
		}
	})
}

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
		var retry = WebRetry{AttemptLimit: 3, Delay: time.Second}
		var response, err = retry.Run(client, func() *http.Request {
			return AssertResultError(http.NewRequest(http.MethodGet, "https://example.org", nil))
		})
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

func TestWebRetryCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var ctx, cancel = context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		var attempts int
		var client = &http.Client{Transport: webRetryTransport(func(request *http.Request) (*http.Response, error) {
			attempts++
			return &http.Response{StatusCode: http.StatusTooManyRequests, Body: http.NoBody}, nil
		})}
		var _, err = (WebRetry{}).Run(client, func() *http.Request {
			return AssertResultError(http.NewRequestWithContext(ctx, http.MethodGet, "https://example.org", nil))
		})
		if !errors.Is(err, context.DeadlineExceeded) || attempts != 1 {
			t.Fatalf("err = %v, attempts = %d", err, attempts)
		}
	})
}
