package gophers

import (
	"math"
	"net/http"
	"strconv"
	"time"
)

type WebRetry struct {
	AttemptLimit int
	Delay        time.Duration
}

const webRetryDefaultAttemptLimit = 4
const webRetryDefaultInitialDelay = 2 * time.Second

func (me WebRetry) getRetryAfter(response *http.Response) time.Duration {
	var value = response.Header.Get("Retry-After")
	if value == "" {
		return 0
	}
	var seconds, err = strconv.ParseUint(value, 10, 64)
	if err == nil {
		return time.Duration(min(seconds, uint64(math.MaxInt64/time.Second))) * time.Second
	}
	var date, dateError = http.ParseTime(value)
	if dateError == nil {
		return time.Until(date)
	}
	return 0
}

// Run retries client.Do errors and HTTP 429 responses using exponential backoff.
// Retry-After sets a minimum delay. The caller owns the final response body.
func (me WebRetry) Run(client *http.Client, requestFactory RequestFactory) (*http.Response, error) {
	var lastAttempt = me.GetAttemptLimit() - 1
	for attempt := 0; ; attempt++ {
		var request = requestFactory()
		var response, networkError = client.Do(request)
		if networkError != nil {
			// A failed redirect can return a response with an already closed body.
			response = nil
		} else if response.StatusCode != http.StatusTooManyRequests {
			return response, nil
		}
		if attempt == lastAttempt {
			return response, networkError
		}

		var delay = me.GetCurrentDelay(attempt)
		if response != nil {
			delay = max(delay, me.getRetryAfter(response))
			response.Body.Close()
		}
		select {
		case <-request.Context().Done():
			return nil, request.Context().Err()
		case <-time.After(delay):
		}
	}
}

func (me WebRetry) GetCurrentDelay(attempt int) time.Duration {
	var delay = me.GetDelay()
	for range attempt {
		delay *= 2
	}
	return delay
}

func (me WebRetry) GetDelay() time.Duration {
	if me.Delay > 0 {
		return me.Delay
	}
	return webRetryDefaultInitialDelay
}

func (me WebRetry) GetAttemptLimit() int {
	if me.AttemptLimit > 0 {
		return me.AttemptLimit
	}
	return webRetryDefaultAttemptLimit
}
