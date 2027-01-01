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

func (me WebRetry) getCurrentDelay(attemptIndex int, response *http.Response) time.Duration {
	var delay = me.getStackedDelay(attemptIndex)
	if response != nil {
		delay = max(delay, me.getRetryAfter(response))
	}
	return delay
}

// Run retries client.Do errors and HTTP 429 responses using exponential backoff.
// Retry-After sets a minimum delay. The caller owns the final response body.
func (me WebRetry) Run(client *http.Client, requestFactory RequestFactory) (*http.Response, error) {
	var response *http.Response
	var networkError error
	for attemptIndex := 0; attemptIndex < me.getAttemptLimit(); attemptIndex++ {
		var request = requestFactory()
		response, networkError = client.Do(request)
		if networkError != nil {
			response = nil // ignore invalid response
		}
		var shouldRetry = me.shouldRetry(response, networkError)
		if !shouldRetry {
			return response, nil
		}
		if attemptIndex == me.getAttemptLimit()-1 {
			break // last attempt
		}
		var delay = me.getCurrentDelay(attemptIndex, response)
		if response != nil {
			response.Body.Close()
		}
		select {
		case <-request.Context().Done():
			return nil, request.Context().Err()
		case <-time.After(delay):
		}
	}
	return response, networkError
}

func (me WebRetry) shouldRetry(response *http.Response, networkError error) bool {
	return networkError != nil ||
		response != nil && response.StatusCode == http.StatusTooManyRequests
}

func (me WebRetry) getStackedDelay(attempt int) time.Duration {
	var delay = me.getDelay()
	for range attempt {
		delay *= 2
	}
	return delay
}

func (me WebRetry) getDelay() time.Duration {
	if me.Delay > 0 {
		return me.Delay
	}
	return webRetryDefaultInitialDelay
}

func (me WebRetry) getAttemptLimit() int {
	if me.AttemptLimit > 0 {
		return me.AttemptLimit
	}
	return webRetryDefaultAttemptLimit
}
